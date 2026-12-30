package integrationtest

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/aibridge/aibridgetest"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/aibridge/metrics"
	"github.com/coder/coder/v2/aibridge/provider"
	codertestutil "github.com/coder/coder/v2/testutil"
)

// gobreaker uses time.Now directly. Start the timeout after the response that
// last opened the circuit, so the circuit is half-open when it fires.
func breakerExpiry(cfg *config.CircuitBreaker) <-chan time.Time {
	return time.After(cfg.Timeout)
}

// requireOpenRejects sends requests to a circuit that opened no earlier than
// openedAfter, while upstream keeps failing, until one is rejected without
// reaching upstream. gobreaker uses the real clock, so a runner stall can
// outlast the open timeout and turn a request into a half-open probe. A probe
// is only valid after the timeout, and its failure must re-open the circuit,
// which starts a new open window. It returns the number of such probes.
func requireOpenRejects(t *testing.T, cfg *config.CircuitBreaker, openedAfter time.Time, doRequest func() int, upstreamCalls *atomic.Int32, trips prometheus.Counter) int {
	t.Helper()

	ctx := codertestutil.Context(t, codertestutil.WaitShort)
	for probes := 0; ; probes++ {
		callsBefore := upstreamCalls.Load()
		tripsBefore := promtest.ToFloat64(trips)
		sent := time.Now()
		require.Equal(t, http.StatusServiceUnavailable, doRequest())
		if upstreamCalls.Load() == callsBefore {
			return probes
		}
		require.Equal(t, callsBefore+1, upstreamCalls.Load(), "only one probe should reach upstream")
		require.Greater(t, time.Since(openedAfter), cfg.Timeout, "open circuit let a request reach upstream before the timeout elapsed")
		require.Equal(t, tripsBefore+1, promtest.ToFloat64(trips), "failed half-open probe should re-open the circuit")
		require.NoError(t, ctx.Err(), "open circuit never rejected a request")
		openedAfter = sent
	}
}

// Common response bodies for circuit breaker tests.
const (
	anthropicOverloadedError = `{"type":"error","error":{"type":"api_error","message":"Internal server error"}}`
	openAIOverloadedError    = `{"error":{"message":"Service Unavailable.","type":"cf_service_unavailable","code":503}}`
)

// circuitBreakerActorID is a fixed actor distinct from defaultActorUUID.
var circuitBreakerActorID = uuid.MustParse("8d0c2f43-6b7e-4a51-9c3d-2e5f1a7b9c04")

func anthropicSuccessResponse(model string) string {
	return fmt.Sprintf(`{"id":"msg_01","type":"message","role":"assistant","content":[{"type":"text","text":"Hello!"}],"model":%q,"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`, model)
}

func openAISuccessResponse(model string) string {
	return fmt.Sprintf(`{"id":"chatcmpl-123","object":"chat.completion","created":1677652288,"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"Hello!"},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":12,"total_tokens":21}}`, model)
}

// TestCircuitBreaker_FullRecoveryCycle tests the complete circuit breaker lifecycle:
// closed → open (after consecutive failures) → half-open (after timeout) → closed (after successful request)
func TestCircuitBreaker_FullRecoveryCycle(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name           string
		errorBody      string
		successBody    string
		requestBody    string
		headers        http.Header
		path           string
		createProvider func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider
		expectProvider string
		expectEndpoint string
		expectModel    string
	}

	tests := []testCase{
		{
			name:           "Anthropic",
			expectProvider: config.ProviderAnthropic,
			expectEndpoint: "/v1/messages",
			expectModel:    "claude-sonnet-4-20250514",
			errorBody:      anthropicOverloadedError,
			successBody:    anthropicSuccessResponse("claude-sonnet-4-20250514"),
			requestBody:    `{"model":"claude-sonnet-4-20250514","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`,
			headers: http.Header{
				"x-api-key":         {"test"},
				"anthropic-version": {"2023-06-01"},
			},
			path: pathAnthropicMessages,
			createProvider: func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider {
				return aibridgetest.NewAnthropicProvider(t, config.Anthropic{
					BaseURL:        upstream.URL,
					HTTPClient:     upstream.Client(),
					KeyPool:        testutil.SingleKeyPool(config.ProviderAnthropic, "test-key"),
					CircuitBreaker: cbConfig,
				}, nil)
			},
		},
		{
			name:           "OpenAI",
			expectProvider: config.ProviderOpenAI,
			expectEndpoint: "/v1/chat/completions",
			expectModel:    "gpt-4o",
			errorBody:      openAIOverloadedError,
			successBody:    openAISuccessResponse("gpt-4o"),
			requestBody:    `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`,
			headers:        http.Header{"Authorization": {"Bearer test-key"}},
			path:           pathOpenAIChatCompletions,
			createProvider: func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider {
				return provider.NewOpenAI(config.OpenAI{
					BaseURL:        upstream.URL,
					HTTPClient:     upstream.Client(),
					KeyPool:        testutil.SingleKeyPool(config.ProviderOpenAI, "test-key"),
					CircuitBreaker: cbConfig,
				})
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var upstreamCalls atomic.Int32
			var shouldFail atomic.Bool
			shouldFail.Store(true)

			// Mock upstream that returns 503 or 200 based on shouldFail flag.
			// x-should-retry: false is required to disable SDK automatic retries (default MaxRetries=2).
			mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("x-should-retry", "false")
				if shouldFail.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(tc.errorBody))
				} else {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(tc.successBody))
				}
			}))
			defer mockUpstream.Close()

			m := metrics.NewMetrics(prometheus.NewRegistry())

			// Create provider with circuit breaker config
			cbConfig := &config.CircuitBreaker{
				FailureThreshold: 2,
				Interval:         time.Minute,
				Timeout:          codertestutil.IntervalMedium,
				MaxRequests:      1,
			}

			ctx := t.Context()
			bridgeServer := newBridgeTestServer(ctx, t, mockUpstream.URL,
				withCustomProvider(tc.createProvider(mockUpstream, cbConfig)),
				withMetrics(m),
				withActor(circuitBreakerActorID, ""),
			)

			doRequest := func() int {
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, []byte(tc.requestBody), tc.headers)
				require.NoError(t, err)
				_, err = io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				return resp.StatusCode
			}

			tripsCounter := m.CircuitBreakerTrips.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel)

			// Phase 1: Trip the circuit breaker
			// First FailureThreshold requests hit upstream, get 503
			openedAfter := time.Now()
			for i := uint32(0); i < cbConfig.FailureThreshold; i++ {
				status := doRequest()
				assert.Equal(t, http.StatusServiceUnavailable, status)
			}
			//nolint:gosec // G115: test constant, no overflow risk
			assert.Equal(t, int32(cbConfig.FailureThreshold), upstreamCalls.Load())

			// Verify metrics show circuit is open
			assert.Equal(t, 1.0, promtest.ToFloat64(tripsCounter), "CircuitBreakerTrips should be 1")

			state := promtest.ToFloat64(m.CircuitBreakerState.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel))
			assert.Equal(t, 1.0, state, "CircuitBreakerState should be 1 (open)")

			// Phase 2: Verify circuit is open
			// Request should be blocked by circuit breaker (no upstream call)
			probes := requireOpenRejects(t, cbConfig, openedAfter, doRequest, &upstreamCalls, tripsCounter)
			assert.Equal(t, float64(1+probes), promtest.ToFloat64(tripsCounter), "CircuitBreakerTrips should count re-opens")

			rejects := promtest.ToFloat64(m.CircuitBreakerRejects.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel))
			assert.Equal(t, 1.0, rejects, "CircuitBreakerRejects should be 1")

			// Phase 3: Wait for timeout to transition to half-open
			<-breakerExpiry(cbConfig)

			// Switch upstream to return success
			shouldFail.Store(false)

			// Phase 4: Recovery - request in half-open state should succeed and close circuit
			upstreamCallsBefore := upstreamCalls.Load()
			status := doRequest()
			assert.Equal(t, http.StatusOK, status, "Request should succeed in half-open state")
			assert.Equal(t, upstreamCallsBefore+1, upstreamCalls.Load(), "Request should reach upstream in half-open state")

			// Verify circuit is now closed
			state = promtest.ToFloat64(m.CircuitBreakerState.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel))
			assert.Equal(t, 0.0, state, "CircuitBreakerState should be 0 (closed) after recovery")

			// Phase 5: Verify circuit is fully functional again
			// Multiple requests should all succeed and reach upstream
			for i := 0; i < 3; i++ {
				status = doRequest()
				assert.Equal(t, http.StatusOK, status, "Request should succeed after circuit closes")
			}

			// All requests should have reached upstream
			assert.Equal(t, upstreamCallsBefore+4, upstreamCalls.Load(), "All requests should reach upstream after circuit closes")

			// Rejects count should not have increased
			rejects = promtest.ToFloat64(m.CircuitBreakerRejects.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel))
			assert.Equal(t, 1.0, rejects, "CircuitBreakerRejects should still be 1 (no new rejects)")
		})
	}
}

// TestCircuitBreaker_HalfOpenFailure tests that a failed request in half-open state
// returns the circuit to open: closed → open → half-open → open
func TestCircuitBreaker_HalfOpenFailure(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name           string
		errorBody      string
		requestBody    string
		headers        http.Header
		path           string
		createProvider func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider
		expectProvider string
		expectEndpoint string
		expectModel    string
	}

	tests := []testCase{
		{
			name:           "Anthropic",
			expectProvider: config.ProviderAnthropic,
			expectEndpoint: "/v1/messages",
			expectModel:    "claude-sonnet-4-20250514",
			errorBody:      anthropicOverloadedError,
			requestBody:    `{"model":"claude-sonnet-4-20250514","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`,
			headers: http.Header{
				"x-api-key":         {"test"},
				"anthropic-version": {"2023-06-01"},
			},
			path: pathAnthropicMessages,
			createProvider: func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider {
				return aibridgetest.NewAnthropicProvider(t, config.Anthropic{
					BaseURL:        upstream.URL,
					HTTPClient:     upstream.Client(),
					KeyPool:        testutil.SingleKeyPool(config.ProviderAnthropic, "test-key"),
					CircuitBreaker: cbConfig,
				}, nil)
			},
		},
		{
			name:           "OpenAI",
			expectProvider: config.ProviderOpenAI,
			expectEndpoint: "/v1/chat/completions",
			expectModel:    "gpt-4o",
			errorBody:      openAIOverloadedError,
			requestBody:    `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`,
			headers:        http.Header{"Authorization": {"Bearer test-key"}},
			path:           pathOpenAIChatCompletions,
			createProvider: func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider {
				return provider.NewOpenAI(config.OpenAI{
					BaseURL:        upstream.URL,
					HTTPClient:     upstream.Client(),
					KeyPool:        testutil.SingleKeyPool(config.ProviderOpenAI, "test-key"),
					CircuitBreaker: cbConfig,
				})
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var upstreamCalls atomic.Int32

			// Mock upstream that always returns 503.
			mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("x-should-retry", "false")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(tc.errorBody))
			}))
			defer mockUpstream.Close()

			m := metrics.NewMetrics(prometheus.NewRegistry())

			cbConfig := &config.CircuitBreaker{
				FailureThreshold: 2,
				Interval:         time.Minute,
				Timeout:          codertestutil.IntervalMedium,
				MaxRequests:      1,
			}

			ctx := t.Context()
			bridgeServer := newBridgeTestServer(ctx, t, mockUpstream.URL,
				withCustomProvider(tc.createProvider(mockUpstream, cbConfig)),
				withMetrics(m),
				withActor(circuitBreakerActorID, ""),
			)

			doRequest := func() int {
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, []byte(tc.requestBody), tc.headers)
				require.NoError(t, err)
				_, err = io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				return resp.StatusCode
			}

			tripsCounter := m.CircuitBreakerTrips.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel)

			// Phase 1: Trip the circuit
			openedAfter := time.Now()
			for i := uint32(0); i < cbConfig.FailureThreshold; i++ {
				status := doRequest()
				assert.Equal(t, http.StatusServiceUnavailable, status)
			}

			assert.Equal(t, 1.0, promtest.ToFloat64(tripsCounter), "CircuitBreakerTrips should be 1")

			// Verify circuit is open
			probes := requireOpenRejects(t, cbConfig, openedAfter, doRequest, &upstreamCalls, tripsCounter)

			// Phase 2: Wait for half-open state
			<-breakerExpiry(cbConfig)

			// Phase 3: Request in half-open state fails, circuit should re-open
			upstreamCallsBefore := upstreamCalls.Load()
			reopenedAfter := time.Now()
			status := doRequest()
			assert.Equal(t, http.StatusServiceUnavailable, status, "Request should fail in half-open state")
			assert.Equal(t, upstreamCallsBefore+1, upstreamCalls.Load(), "Request should reach upstream in half-open state")

			// Verify metrics: the half-open failure tripped the circuit again
			assert.Equal(t, float64(2+probes), promtest.ToFloat64(tripsCounter), "CircuitBreakerTrips should increase after half-open failure")

			state := promtest.ToFloat64(m.CircuitBreakerState.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel))
			assert.Equal(t, 1.0, state, "CircuitBreakerState should be 1 (open) after half-open failure")

			// Circuit should be open again - next request should be rejected without reaching upstream
			reopenProbes := requireOpenRejects(t, cbConfig, reopenedAfter, doRequest, &upstreamCalls, tripsCounter)
			assert.Equal(t, float64(2+probes+reopenProbes), promtest.ToFloat64(tripsCounter), "CircuitBreakerTrips should count re-opens")
		})
	}
}

// TestCircuitBreaker_HalfOpenMaxRequests tests that MaxRequests limits concurrent
// requests in half-open state. Requests beyond the limit should be rejected.
func TestCircuitBreaker_HalfOpenMaxRequests(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name           string
		errorBody      string
		successBody    string
		requestBody    string
		headers        http.Header
		path           string
		createProvider func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider
		expectProvider string
		expectEndpoint string
		expectModel    string
	}

	tests := []testCase{
		{
			name:           "Anthropic",
			expectProvider: config.ProviderAnthropic,
			expectEndpoint: "/v1/messages",
			expectModel:    "claude-sonnet-4-20250514",
			errorBody:      anthropicOverloadedError,
			successBody:    anthropicSuccessResponse("claude-sonnet-4-20250514"),
			requestBody:    `{"model":"claude-sonnet-4-20250514","max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`,
			headers: http.Header{
				"x-api-key":         {"test"},
				"anthropic-version": {"2023-06-01"},
			},
			path: pathAnthropicMessages,
			createProvider: func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider {
				return aibridgetest.NewAnthropicProvider(t, config.Anthropic{
					BaseURL:        upstream.URL,
					HTTPClient:     upstream.Client(),
					KeyPool:        testutil.SingleKeyPool(config.ProviderAnthropic, "test-key"),
					CircuitBreaker: cbConfig,
				}, nil)
			},
		},
		{
			name:           "OpenAI",
			expectProvider: config.ProviderOpenAI,
			expectEndpoint: "/v1/chat/completions",
			expectModel:    "gpt-4o",
			errorBody:      openAIOverloadedError,
			successBody:    openAISuccessResponse("gpt-4o"),
			requestBody:    `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`,
			headers:        http.Header{"Authorization": {"Bearer test-key"}},
			path:           pathOpenAIChatCompletions,
			createProvider: func(upstream *httptest.Server, cbConfig *config.CircuitBreaker) provider.Provider {
				return provider.NewOpenAI(config.OpenAI{
					BaseURL:        upstream.URL,
					HTTPClient:     upstream.Client(),
					KeyPool:        testutil.SingleKeyPool(config.ProviderOpenAI, "test-key"),
					CircuitBreaker: cbConfig,
				})
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var upstreamCalls atomic.Int32
			var shouldFail atomic.Bool
			shouldFail.Store(true)

			// Hold successful probes until all excess requests have been rejected.
			probes := make(chan struct{})
			release := sync.OnceFunc(func() { close(probes) })
			mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("x-should-retry", "false")
				if shouldFail.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(tc.errorBody))
				} else {
					<-probes
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(tc.successBody))
				}
			}))
			defer mockUpstream.Close()

			m := metrics.NewMetrics(prometheus.NewRegistry())

			const maxRequests = 2
			cbConfig := &config.CircuitBreaker{
				FailureThreshold: 2,
				Interval:         time.Minute,
				Timeout:          codertestutil.IntervalMedium,
				MaxRequests:      maxRequests, // Allow only 2 concurrent requests in half-open
			}

			ctx := t.Context()
			bridgeServer := newBridgeTestServer(ctx, t, mockUpstream.URL,
				withCustomProvider(tc.createProvider(mockUpstream, cbConfig)),
				withMetrics(m),
				withActor(circuitBreakerActorID, ""),
			)

			doRequest := func() int {
				resp, err := bridgeServer.makeRequest(t, http.MethodPost, tc.path, []byte(tc.requestBody), tc.headers)
				if !assert.NoError(t, err) {
					return 0
				}
				_, err = io.ReadAll(resp.Body)
				assert.NoError(t, err)
				assert.NoError(t, resp.Body.Close())
				return resp.StatusCode
			}

			// Phase 1: Trip the circuit
			openedAfter := time.Now()
			for i := uint32(0); i < cbConfig.FailureThreshold; i++ {
				status := doRequest()
				assert.Equal(t, http.StatusServiceUnavailable, status)
			}

			// Verify circuit is open
			requireOpenRejects(t, cbConfig, openedAfter, doRequest, &upstreamCalls,
				m.CircuitBreakerTrips.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel))

			// Phase 2: Wait for half-open state and switch upstream to success
			<-breakerExpiry(cbConfig)
			shouldFail.Store(false)
			upstreamCalls.Store(0)

			// Phase 3: Send concurrent requests (more than MaxRequests)
			const totalRequests = 5
			var wg sync.WaitGroup
			responses := make(chan int, totalRequests)

			defer wg.Wait()
			defer release()
			for range totalRequests {
				wg.Go(func() {
					responses <- doRequest()
				})
			}

			waitCtx := codertestutil.Context(t, testutil.WaitLong)
			for range totalRequests - maxRequests {
				assert.Equal(t, http.StatusServiceUnavailable, codertestutil.RequireReceive(waitCtx, t, responses))
			}
			release()
			for range maxRequests {
				assert.Equal(t, http.StatusOK, codertestutil.RequireReceive(waitCtx, t, responses))
			}

			// Verify only MaxRequests reached upstream
			assert.Equal(t, int32(maxRequests), upstreamCalls.Load(),
				"Only MaxRequests (%d) should reach upstream in half-open state", maxRequests)

			// Verify rejects metric increased
			rejects := promtest.ToFloat64(m.CircuitBreakerRejects.WithLabelValues(tc.expectProvider, tc.expectEndpoint, tc.expectModel))
			assert.Equal(t, float64(1+totalRequests-maxRequests), rejects,
				"CircuitBreakerRejects should include half-open rejections")
		})
	}
}

// TestCircuitBreaker_PerModelIsolation tests that circuit breakers are independent per model.
// Rate limits on one model should not affect other models on the same endpoint.
func TestCircuitBreaker_PerModelIsolation(t *testing.T) {
	t.Parallel()

	var sonnetCalls, haikuCalls atomic.Int32
	var sonnetShouldFail atomic.Bool
	sonnetShouldFail.Store(true)

	// Mock upstream that returns different responses based on model in request
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-should-retry", "false")

		if strings.Contains(string(body), "claude-sonnet-4-20250514") {
			sonnetCalls.Add(1)
			if sonnetShouldFail.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(anthropicOverloadedError))
			} else {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(anthropicSuccessResponse("claude-sonnet-4-20250514")))
			}
		} else if strings.Contains(string(body), "claude-3-5-haiku-20241022") {
			haikuCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(anthropicSuccessResponse("claude-3-5-haiku-20241022")))
		}
	}))
	defer mockUpstream.Close()

	m := metrics.NewMetrics(prometheus.NewRegistry())

	cbConfig := &config.CircuitBreaker{
		FailureThreshold: 2,
		Interval:         time.Minute,
		Timeout:          codertestutil.IntervalMedium,
		MaxRequests:      1,
	}
	ctx := t.Context()
	bridgeServer := newBridgeTestServer(ctx, t, mockUpstream.URL,
		withCustomProvider(aibridgetest.NewAnthropicProvider(t, config.Anthropic{
			BaseURL:        mockUpstream.URL,
			HTTPClient:     mockUpstream.Client(),
			KeyPool:        testutil.SingleKeyPool(config.ProviderAnthropic, "test-key"),
			CircuitBreaker: cbConfig,
		}, nil)),
		withMetrics(m),
		withActor(circuitBreakerActorID, ""),
	)

	doRequest := func(model string) int {
		body := fmt.Sprintf(`{"model":%q,"max_tokens":1024,"messages":[{"role":"user","content":"hi"}]}`, model)
		resp, err := bridgeServer.makeRequest(t, http.MethodPost, pathAnthropicMessages, []byte(body), http.Header{
			"x-api-key":         {"test"},
			"anthropic-version": {"2023-06-01"},
		})
		require.NoError(t, err)
		_, err = io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		return resp.StatusCode
	}

	sonnetTrips := m.CircuitBreakerTrips.WithLabelValues(config.ProviderAnthropic, "/v1/messages", "claude-sonnet-4-20250514")

	// Phase 1: Trip the circuit for sonnet model
	openedAfter := time.Now()
	for i := uint32(0); i < cbConfig.FailureThreshold; i++ {
		status := doRequest("claude-sonnet-4-20250514")
		assert.Equal(t, http.StatusServiceUnavailable, status)
	}
	//nolint:gosec // G115: test constant, no overflow risk
	assert.Equal(t, int32(cbConfig.FailureThreshold), sonnetCalls.Load())

	// Verify sonnet metrics show circuit is open
	assert.Equal(t, 1.0, promtest.ToFloat64(sonnetTrips), "Sonnet CircuitBreakerTrips should be 1")

	sonnetState := promtest.ToFloat64(m.CircuitBreakerState.WithLabelValues(config.ProviderAnthropic, "/v1/messages", "claude-sonnet-4-20250514"))
	assert.Equal(t, 1.0, sonnetState, "Sonnet CircuitBreakerState should be 1 (open)")

	// Verify sonnet circuit is open
	requireOpenRejects(t, cbConfig, openedAfter, func() int { return doRequest("claude-sonnet-4-20250514") }, &sonnetCalls, sonnetTrips)

	expiry := breakerExpiry(cbConfig)

	// Phase 2: Haiku model should still work (independent circuit)
	status := doRequest("claude-3-5-haiku-20241022")
	assert.Equal(t, http.StatusOK, status, "Haiku should succeed while sonnet circuit is open")
	assert.Equal(t, int32(1), haikuCalls.Load(), "Haiku call should reach upstream")

	// Make multiple haiku requests - all should succeed
	for i := 0; i < 3; i++ {
		status = doRequest("claude-3-5-haiku-20241022")
		assert.Equal(t, http.StatusOK, status, "Haiku should continue to succeed")
	}
	assert.Equal(t, int32(4), haikuCalls.Load(), "All haiku calls should reach upstream")

	// Verify haiku circuit is still closed (no trips)
	haikuTrips := promtest.ToFloat64(m.CircuitBreakerTrips.WithLabelValues(config.ProviderAnthropic, "/v1/messages", "claude-3-5-haiku-20241022"))
	assert.Equal(t, 0.0, haikuTrips, "Haiku CircuitBreakerTrips should be 0")

	haikuState := promtest.ToFloat64(m.CircuitBreakerState.WithLabelValues(config.ProviderAnthropic, "/v1/messages", "claude-3-5-haiku-20241022"))
	assert.Equal(t, 0.0, haikuState, "Haiku CircuitBreakerState should be 0 (closed)")

	// Phase 3: Sonnet recovers after timeout
	<-expiry
	sonnetShouldFail.Store(false)

	status = doRequest("claude-sonnet-4-20250514")
	assert.Equal(t, http.StatusOK, status, "Sonnet should recover after timeout")

	// Verify sonnet circuit is now closed
	sonnetState = promtest.ToFloat64(m.CircuitBreakerState.WithLabelValues(config.ProviderAnthropic, "/v1/messages", "claude-sonnet-4-20250514"))
	assert.Equal(t, 0.0, sonnetState, "Sonnet CircuitBreakerState should be 0 (closed) after recovery")
}
