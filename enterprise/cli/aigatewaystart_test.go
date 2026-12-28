//go:build !slim

package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/coder/v2/coderd/aibridgedserver"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/pty/ptytest"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/serpent"
)

// The end-to-end tests in this file run the real `ai-gateway start` command
// against a real coderd and only observe the public surface.
//
// Readiness state transitions, shutdown ordering, and the classification of
// dial errors are asserted directly, using the internals of gateway struct in
// aigatewaystart_internal_test.go.

// aiGatewayChatCompletionRequest is the LLM request sent through the gateway. The
// model is asserted against the recorded interception.
const aiGatewayChatCompletionRequest = `{"messages":[{"role":"user","content":"standalone gateway e2e"}],"model":"gpt-4.1"}`

// aiGatewayUpstreamResponse is the fixed completion the mock upstream LLM API
// returns, so the test can recognize it in the gateway's response.
const aiGatewayUpstreamResponse = `{
  "id": "chatcmpl-e2e",
  "object": "chat.completion",
  "created": 1753343279,
  "model": "gpt-4.1",
  "choices": [
    {
      "index": 0,
      "message": {"role": "assistant", "content": "standalone gateway e2e response"},
      "finish_reason": "stop"
    }
  ],
  "usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
}`

const (
	aiGatewayStreamFirstChunk = `data: {"id":"chatcmpl-e2e","object":"chat.completion.chunk","created":1753343279,"model":"gpt-4.1","choices":[{"index":0,"delta":{"role":"assistant","content":"first half"},"finish_reason":null}]}` + "\n\n"
	aiGatewayStreamFinalChunk = `data: {"id":"chatcmpl-e2e","object":"chat.completion.chunk","created":1753343279,"model":"gpt-4.1","choices":[{"index":0,"delta":{"content":" second half"},"finish_reason":"stop"}]}` + "\n\n" + "data: [DONE]\n\n"
)

const (
	aiGatewayHealthzPath = "/healthz"
	aiGatewayReadyzPath  = "/readyz"
	// aiGatewayChatCompletionPath is the LLM route on the gateway's own
	// listener. The aibridge mux routes by provider name, so the first segment
	// is the name the provider is registered under.
	aiGatewayChatCompletionPath = "/openai/v1/chat/completions"
)

// aiGatewayDeployment is a coderd entitled for the AI Gateway, with a gateway key, a
// configured provider backed by a mock upstream, and a member user whose
// session token authenticates LLM traffic.
type aiGatewayDeployment struct {
	client       *codersdk.Client
	userClient   *codersdk.Client
	user         codersdk.User
	key          string
	keyID        uuid.UUID
	upstreamHits *atomic.Int32
}

func setupAIGatewayCoderdenttestDeployment(t *testing.T, mutate ...func(*coderdenttest.Options)) (*codersdk.Client, codersdk.CreateFirstUserResponse) {
	dv := coderdtest.DeploymentValues(t)
	dv.AI.BridgeConfig.Enabled = serpent.Bool(true)
	opts := &coderdenttest.Options{
		Options: &coderdtest.Options{DeploymentValues: dv},
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{codersdk.FeatureAIBridge: 1},
		},
	}
	for _, m := range mutate {
		m(opts)
	}
	return coderdenttest.New(t, opts)
}

// aiGatewayDeploymentConfig is the deployment shape a test needs.
type aiGatewayDeploymentConfig struct {
	// upstream serves the mock LLM API the provider points at.
	upstream http.HandlerFunc
	// coderdOptions mutates coderd's options before it starts.
	coderdOptions func(*coderdenttest.Options)
}

type aiGatewayDeploymentOption func(*aiGatewayDeploymentConfig)

// withAIGatewayUpstream replaces the mock LLM API. Requests are still counted
// in aiGatewayDeployment.upstreamHits.
func withAIGatewayUpstream(handler http.HandlerFunc) aiGatewayDeploymentOption {
	return func(cfg *aiGatewayDeploymentConfig) {
		cfg.upstream = handler
	}
}

// withAIGatewayCoderdOptions mutates coderd's options.
func withAIGatewayCoderdOptions(mutate func(*coderdenttest.Options)) aiGatewayDeploymentOption {
	return func(cfg *aiGatewayDeploymentConfig) {
		cfg.coderdOptions = mutate
	}
}

func setupAIGatewayDeployment(ctx context.Context, t *testing.T, opts ...aiGatewayDeploymentOption) *aiGatewayDeployment {
	t.Helper()

	cfg := aiGatewayDeploymentConfig{
		upstream: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(aiGatewayUpstreamResponse))
		},
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	var coderdMutations []func(*coderdenttest.Options)
	if cfg.coderdOptions != nil {
		coderdMutations = append(coderdMutations, cfg.coderdOptions)
	}
	client, firstUser := setupAIGatewayCoderdenttestDeployment(t, coderdMutations...)

	//nolint:gocritic // Owner role is needed for gateway key management.
	key, err := client.CreateAIGatewayKey(ctx, codersdk.CreateAIGatewayKeyRequest{Name: "e2e"})
	require.NoError(t, err)

	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		cfg.upstream(w, r)
	}))
	t.Cleanup(upstream.Close)

	//nolint:gocritic // Owner role is needed for provider management.
	_, err = client.CreateAIProvider(ctx, codersdk.CreateAIProviderRequest{
		Type:    codersdk.AIProviderTypeOpenAI,
		Name:    "openai",
		Enabled: true,
		BaseURL: upstream.URL,
		APIKeys: []string{"sk-e2e"},
	})
	require.NoError(t, err)

	userClient, user := coderdtest.CreateAnotherUser(t, client, firstUser.OrganizationID)

	return &aiGatewayDeployment{
		client:       client,
		userClient:   userClient,
		user:         user,
		key:          key.Key,
		keyID:        key.ID,
		upstreamHits: &hits,
	}
}

// withAIGatewayEnv sets an environment variable on the gateway invocation. The
// command resolves its options from the invocation's environment, so a test
// configures the gateway process the way a deployment would, without mutating
// the test process's environment.
func withAIGatewayEnv(name, value string) func(*serpent.Invocation) {
	return func(inv *serpent.Invocation) {
		inv.Environ.Set(name, value)
	}
}

// startAIGatewayCommand runs `ai-gateway start` and returns the base URL of
// its HTTP listener, discovered from the startup log line, together with the
// command's error waiter. Each option mutates the invocation before it starts.
func startAIGatewayCommand(ctx context.Context, t *testing.T, coderURL, key string, opts ...func(*serpent.Invocation)) (string, *clitest.ErrorWaiter) {
	t.Helper()

	inv, _ := newCLI(t,
		"ai-gateway", "start",
		"--url", coderURL,
		"--key", key,
		"--http-address", "127.0.0.1:0",
	)
	inv = inv.WithContext(ctx)
	for _, opt := range opts {
		opt(inv)
	}
	pty := ptytest.New(t).Attach(inv)
	waiter := clitest.StartWithWaiter(t, inv)

	// Extract bound address from the startup log.
	pty.ExpectMatch(ctx, "standalone AI Gateway listening")
	line := pty.ReadLine(ctx)
	matches := regexp.MustCompile(`address=([0-9.]+:[0-9]+)`).FindStringSubmatch(line)
	require.Len(t, matches, 2, "listener address not found in startup log: %q", line)
	return "http://" + matches[1], waiter
}

// newAIGatewayTestClient returns an HTTP client with its own transport.
// Parallel CLI tests call http.DefaultClient.CloseIdleConnections() during
// command cleanup, which breaks in-flight requests on the shared default
// transport, so requests to the gateway must not use http.DefaultClient.
func newAIGatewayTestClient(t *testing.T) *http.Client {
	t.Helper()

	transport := http.DefaultTransport.(*http.Transport).Clone()
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}

// aiGatewayStatus probes probeURL with client and reports transport errors.
func aiGatewayStatus(ctx context.Context, client *http.Client, probeURL string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// requireAIGatewayStatus asserts the status of a single probe.
func requireAIGatewayStatus(ctx context.Context, t *testing.T, probeURL string, want int) {
	t.Helper()

	got, err := aiGatewayStatus(ctx, newAIGatewayTestClient(t), probeURL)
	require.NoError(t, err)
	require.Equal(t, want, got, "unexpected status for %s", probeURL)
}

// requireEventualAIGatewayStatus waits for probeURL to return want, tolerating
// transport errors while the gateway converges.
func requireEventualAIGatewayStatus(ctx context.Context, t *testing.T, probeURL string, want int) {
	t.Helper()

	client := newAIGatewayTestClient(t)
	require.Eventuallyf(t, func() bool {
		got, err := aiGatewayStatus(ctx, client, probeURL)
		return err == nil && got == want
	}, testutil.WaitLong, testutil.IntervalFast, "%s never returned %d", probeURL, want)
}

// startUnreachableCoderd starts a coderd stub that answers 503 to every
// request, so the gateway daemon keeps retrying its control connection instead
// of completing. It returns the stub's URL.
func startUnreachableCoderd(t *testing.T) string {
	t.Helper()

	coderSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(coderSrv.Close)
	return coderSrv.URL
}

// TestAIGatewayStartE2E drives every part of the standalone gateway plumbing
// once through public surface only: the CLI starts with flags, connects to
// coderd with a gateway key, reports health and readiness, proxies an LLM
// request from a real client to a real upstream, records the interception in
// coderd, and shuts down cleanly.
func TestAIGatewayStartE2E(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	// Given: a coderd entitled for the AI Gateway, with a key and a provider.
	dep := setupAIGatewayDeployment(ctx, t)

	// When: the gateway starts against that coderd.
	baseURL, waiter := startAIGatewayCommand(ctx, t, dep.client.URL.String(), dep.key)

	// Then: liveness holds as soon as the listener is bound, and readiness
	// follows the DRPC connection and the provider load.
	requireAIGatewayStatus(ctx, t, baseURL+aiGatewayHealthzPath, http.StatusOK)
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)

	// When: a user sends an LLM request to the gateway.
	result := postChatCompletionAndRead(ctx, newAIGatewayTestClient(t), baseURL+aiGatewayChatCompletionPath,
		dep.userClient.SessionToken(), aiGatewayChatCompletionRequest)

	// Then: the upstream's response reaches the caller.
	require.NoError(t, result.err)
	require.Equal(t, http.StatusOK, result.status, "body: %s", result.body)
	require.Contains(t, string(result.body), "standalone gateway e2e response")
	require.Equal(t, int32(1), dep.upstreamHits.Load())

	// Then: coderd records the interception, attributed to that user.
	sessions := requireAIGatewaySessions(ctx, t, dep, 1)
	require.Equal(t, dep.user.Username, sessions[0].Initiator.Username)

	// When: the command is canceled.
	waiter.Cancel()
	// Then: it exits cleanly.
	require.NoError(t, waiter.Wait())
}

// TestAIGatewayStartE2E_ProviderTest dispatches provider tests on a coderd
// whose only gateway is standalone, and expects that gateway to probe the
// upstream named in the test and report the result.
func TestAIGatewayStartE2E_ProviderTest(t *testing.T) {
	t.Parallel()

	const goodKey = "good-key"
	ctx := testutil.Context(t, testutil.WaitLong)

	dv := coderdtest.DeploymentValues(t)
	dv.AI.BridgeConfig.Enabled = serpent.Bool(true)
	client, _, api, _ := coderdenttest.NewWithAPI(t, &coderdenttest.Options{
		Options: &coderdtest.Options{DeploymentValues: dv},
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{codersdk.FeatureAIBridge: 1},
		},
	})
	//nolint:gocritic // Owner role is needed for gateway key management.
	key, err := client.CreateAIGatewayKey(ctx, codersdk.CreateAIGatewayKeyRequest{Name: "e2e"})
	require.NoError(t, err)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+goodKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(upstream.Close)

	_, waiter := startAIGatewayCommand(ctx, t, client.URL.String(), key.Key)

	for _, tc := range []struct {
		key         string
		wantOK      bool
		wantMessage string
	}{
		{key: goodKey, wantOK: true},
		{key: "bad-key", wantMessage: "rejected the API key"},
	} {
		var result *proto.AIProviderTestResult
		// The gateway starts watching for tests asynchronously.
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			var err error
			result, err = api.AGPL.AIProviderTests.Dispatch(ctx, &proto.AIProvider{
				Type:    "openai",
				Name:    "under-test",
				BaseUrl: upstream.URL,
				Keys:    []string{tc.key},
			})
			if errors.Is(err, aibridgedserver.ErrNoGatewayAvailable) {
				return false
			}
			require.NoError(t, err)
			return true
		}, testutil.IntervalFast)

		require.Equal(t, tc.wantOK, result.GetOk(), result.GetMessage())
		require.Contains(t, result.GetMessage(), tc.wantMessage)
	}

	waiter.Cancel()
	require.NoError(t, waiter.Wait())
}

// TestAIGatewayStartE2E_ReverseProxyExperiment covers the startup mode
// selection of the standalone gateway. The gateway process reads the
// experiment from its own environment, and the selected mode decides which
// handler serves LLM traffic: the reverse proxy router or the interception pool.
func TestAIGatewayStartE2E_ReverseProxyExperiment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		// gatewayExperiments is CODER_EXPERIMENTS for the gateway process.
		gatewayExperiments string
		coderdOptions      func(*coderdenttest.Options)
		wantStatus         int
		wantBody           string
		wantUpstreamHits   int32
		wantSessions       int
	}{
		{
			// Proxy mode forwards bridged requests and records the interception.
			name:               "ProxyModeWithoutMCP",
			gatewayExperiments: string(codersdk.ExperimentAIGatewayReverseProxy),
			wantStatus:         http.StatusOK,
			wantBody:           "standalone gateway e2e response",
			wantUpstreamHits:   1,
			wantSessions:       1,
		},
		{
			// The experiment is a property of the gateway process, so coderd
			// enabling it does not change the gateway's mode.
			name: "InterceptionWhenGatewayExperimentUnset",
			coderdOptions: func(opts *coderdenttest.Options) {
				opts.DeploymentValues.Experiments = serpent.StringArray{string(codersdk.ExperimentAIGatewayReverseProxy)}
			},
			wantStatus:       http.StatusOK,
			wantBody:         "standalone gateway e2e response",
			wantUpstreamHits: 1,
			wantSessions:     1,
		},
		{
			// MCP injection requires interception, so a configured MCP server
			// makes the gateway fall back to it despite the experiment.
			name:               "InterceptionFallbackWhenMCPConfigured",
			gatewayExperiments: string(codersdk.ExperimentAIGatewayReverseProxy),
			coderdOptions: func(opts *coderdenttest.Options) {
				opts.ExternalAuthConfigs = []*externalauth.Config{{
					ID: "mcp-provider",
					// The user holds no external auth link, so no MCP proxy
					// is built for the request and this URL is never dialed.
					MCPURL: "http://127.0.0.1:1/mcp",
				}}
			},
			wantStatus:       http.StatusOK,
			wantBody:         "standalone gateway e2e response",
			wantUpstreamHits: 1,
			wantSessions:     1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			// Given: a coderd entitled for the AI Gateway, with a key and an
			// enabled provider backed by a mock upstream.
			var depOpts []aiGatewayDeploymentOption
			if tc.coderdOptions != nil {
				depOpts = append(depOpts, withAIGatewayCoderdOptions(tc.coderdOptions))
			}
			dep := setupAIGatewayDeployment(ctx, t, depOpts...)

			// When: the gateway starts with that environment.
			var invOpts []func(*serpent.Invocation)
			if tc.gatewayExperiments != "" {
				invOpts = append(invOpts, withAIGatewayEnv("CODER_EXPERIMENTS", tc.gatewayExperiments))
			}
			baseURL, waiter := startAIGatewayCommand(ctx, t, dep.client.URL.String(), dep.key, invOpts...)

			// Then: it becomes ready in either mode, which requires the mode
			// selection and the initial provider load to have completed.
			requireAIGatewayStatus(ctx, t, baseURL+aiGatewayHealthzPath, http.StatusOK)
			requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)

			// When: a user sends an LLM request to the gateway.
			result := postChatCompletionAndRead(ctx, newAIGatewayTestClient(t), baseURL+aiGatewayChatCompletionPath,
				dep.userClient.SessionToken(), aiGatewayChatCompletionRequest)

			// Then: the selected handler serves it.
			require.NoError(t, result.err)
			require.Equal(t, tc.wantStatus, result.status, "body: %s", result.body)
			require.Contains(t, string(result.body), tc.wantBody)
			require.NotContains(t, string(result.body), "sk-e2e", "provider credentials must not reach the caller")
			require.Equal(t, tc.wantUpstreamHits, dep.upstreamHits.Load())

			// Then: coderd records an interception only for a served request.
			sessions := requireAIGatewaySessions(ctx, t, dep, tc.wantSessions)
			if tc.wantSessions > 0 {
				require.Equal(t, dep.user.Username, sessions[0].Initiator.Username)
			}

			// When: the command is canceled. Then: it exits cleanly.
			waiter.Cancel()
			require.NoError(t, waiter.Wait())
		})
	}
}

// TestAIGatewayStartE2E_InvalidKey covers the fatal error plumbing: a gateway
// started with a key coderd rejects must exit with the rejection instead of
// retrying forever.
func TestAIGatewayStartE2E_InvalidKey(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	client, _ := setupAIGatewayCoderdenttestDeployment(t)

	// When: the gateway starts with invalid key.
	inv, _ := newCLI(t,
		"ai-gateway", "start",
		"--url", client.URL.String(),
		"--key", "not-a-valid-key",
		"--http-address", "127.0.0.1:0",
	)
	inv = inv.WithContext(ctx)
	waiter := clitest.StartWithWaiter(t, inv)

	// Then: it exits with error without retrying.
	require.ErrorContains(t, waiter.Wait(), "AI Gateway key invalid")
}

// TestAIGatewayStart_HealthBeforeReady covers the split between liveness and
// readiness: the listener serves /healthz as soon as it is bound, while
// /readyz stays 503 until the daemon reaches coderd.
func TestAIGatewayStart_HealthBeforeReady(t *testing.T) {
	t.Parallel()

	// Given: a coderd that always answers 503, so the daemon keeps retrying.
	coderURL := startUnreachableCoderd(t)

	ctx := testutil.Context(t, testutil.WaitShort)
	// When: the gateway starts and binds its listener.
	baseURL, _ := startAIGatewayCommand(ctx, t, coderURL, "test-key")

	// Then: healthz is already 200 while readyz stays 503.
	// The startup log line is emitted after the bind, so no retry is needed.
	requireAIGatewayStatus(ctx, t, baseURL+aiGatewayHealthzPath, http.StatusOK)
	requireAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusServiceUnavailable)
}

// TestAIGatewayStartE2E_RevokedKey covers revocation of a key that is already
// in use. coderd closes the active session, the gateway redials, and the 401
// on that redial must terminate the command.
func TestAIGatewayStartE2E_RevokedKey(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	// Given: a ready gateway, and a coderd whose key check ticker the test drives.
	keyCheck := make(chan time.Time, 1)
	dep := setupAIGatewayDeployment(ctx, t, withAIGatewayCoderdOptions(func(opts *coderdenttest.Options) {
		opts.NewTicker = func(time.Duration) (<-chan time.Time, func()) {
			return keyCheck, func() {}
		}
	}))

	baseURL, waiter := startAIGatewayCommand(ctx, t, dep.client.URL.String(), dep.key)
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)

	// When: the key is deleted and coderd runs its check.
	//nolint:gocritic // Owner role is needed for gateway key management.
	require.NoError(t, dep.client.DeleteAIGatewayKey(ctx, dep.keyID))
	keyCheck <- time.Now()

	// Then: the 401 on the gateway's redial terminates the command.
	require.ErrorContains(t, waiter.Wait(), "AI Gateway key invalid")
}

// connTrackingListener records the connections it accepts so a test can close
// them while the listener keeps accepting new ones.
//
// It is needed because the gateway's connection to coderd is a websocket, and
// httputil.ReverseProxy serves the resulting 101 by hijacking its inbound
// connection and splicing bytes for the life of the upgrade. httptest.Server
// deletes a connection from its tracking set on http.StateHijacked, so
// CloseClientConnections can no longer reach it, and the handler that would
// observe the proxy being unhealthy never runs again for an established
// websocket. Accept happens before any of that, so the raw net.Conn kept here
// stays closable.
type connTrackingListener struct {
	net.Listener

	mu    sync.Mutex
	conns []net.Conn
}

func (l *connTrackingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.conns = append(l.conns, conn)
	return conn, nil
}

// closeConns closes every connection accepted so far and stops tracking them,
// so connections established afterwards survive. The listener itself stays
// open.
func (l *connTrackingListener) closeConns() {
	l.mu.Lock()
	conns := l.conns
	l.conns = nil
	l.mu.Unlock()

	for _, conn := range conns {
		_ = conn.Close()
	}
}

// chaosProxy sits between the standalone gateway and coderd so tests can
// simulate network failures and coderd unavailability. While unhealthy
// it answers 503, which the connect loop classifies as transient and retries.
type chaosProxy struct {
	srv      *httptest.Server
	listener *connTrackingListener
	healthy  atomic.Bool
}

func newChaosProxy(t *testing.T, target *url.URL) *chaosProxy {
	t.Helper()

	p := &chaosProxy{}
	p.healthy.Store(true)
	reverse := httputil.NewSingleHostReverseProxy(target)
	reverse.ErrorLog = log.New(testutil.NewTestLogWriter(t), "chaosProxy: ", 0)
	p.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !p.healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		reverse.ServeHTTP(w, r)
	}))
	p.listener = &connTrackingListener{Listener: p.srv.Listener}
	p.srv.Listener = p.listener
	p.srv.Start()
	t.Cleanup(p.srv.Close)
	return p
}

func (p *chaosProxy) setHealthy(healthy bool) {
	p.healthy.Store(healthy)
}

// disconnect makes coderd both unreachable and unavailable. Closing the proxy's
// connections takes the gateway's multiplexed websocket down with them.
func (p *chaosProxy) disconnect() {
	p.setHealthy(false)
	p.listener.closeConns()
}

// aiGatewayResponse is the outcome of an LLM request sent through a gateway.
type aiGatewayResponse struct {
	status int
	body   []byte
	err    error
}

// postChatCompletion sends an LLM request with client and returns the response
// with its body unread. The caller owns the body.
//
//nolint:bodyclose // The caller owns and closes the body.
func postChatCompletion(ctx context.Context, client *http.Client, endpoint, token, requestBody string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(requestBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	return client.Do(req)
}

// postChatCompletionAndRead sends an LLM request with client, reads the whole
// response, and reports transport errors.
func postChatCompletionAndRead(ctx context.Context, client *http.Client, endpoint, token, requestBody string) aiGatewayResponse {
	resp, err := postChatCompletion(ctx, client, endpoint, token, requestBody)
	if err != nil {
		return aiGatewayResponse{err: err}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	return aiGatewayResponse{status: resp.StatusCode, body: body, err: err}
}

// requireAIGatewaySessions waits for coderd to have recorded 'want' sessions for
// the deployment's user and returns them.
func requireAIGatewaySessions(ctx context.Context, t *testing.T, dep *aiGatewayDeployment, want int) []codersdk.AIBridgeSession {
	t.Helper()

	var (
		sessions []codersdk.AIBridgeSession
		lastErr  error
	)
	require.Eventuallyf(t, func() bool {
		//nolint:gocritic // Owner (or Auditor) role is needed to read sessions.
		resp, err := dep.client.AIBridgeListSessions(ctx, codersdk.AIBridgeListSessionsFilter{
			Initiator: dep.user.Username,
		})
		lastErr = err
		if err != nil {
			return false
		}
		sessions = resp.Sessions
		return len(sessions) == want
	}, testutil.WaitLong, testutil.IntervalFast,
		"expected %d recorded session(s), got %d, last error: %v", want, len(sessions), lastErr)
	return sessions
}

// TestAIGatewayStartE2E_ReconnectAfterDisconnect covers a coderd outage: the
// gateway serves LLM traffic again once coderd returns, without any operator
// intervention, which requires the provider cache and the recorder to recover
// alongside the DRPC connection.
func TestAIGatewayStartE2E_ReconnectAfterDisconnect(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	dep := setupAIGatewayDeployment(ctx, t)

	// Given: a ready gateway, reaching coderd through a chaos proxy.
	proxy := newChaosProxy(t, dep.client.URL)
	baseURL, _ := startAIGatewayCommand(ctx, t, proxy.srv.URL, dep.key)
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)

	// When: a request arrives while coderd is reachable.
	before := postChatCompletionAndRead(ctx, newAIGatewayTestClient(t), baseURL+aiGatewayChatCompletionPath,
		dep.userClient.SessionToken(), aiGatewayChatCompletionRequest)

	// Then: it is served and recorded.
	require.NoError(t, before.err)
	require.Equal(t, http.StatusOK, before.status, "body: %s", before.body)
	requireAIGatewaySessions(ctx, t, dep, 1)

	// When: coderd becomes unreachable.
	proxy.disconnect()

	// Then: readiness withdraws.
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusServiceUnavailable)

	// When: coderd is reachable again.
	proxy.setHealthy(true)

	// Then: readiness recovers with no intervention.
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)

	// Then: a new request is served and both interceptions are recorded, so the
	// provider cache and the recorder recovered with the connection.
	after := postChatCompletionAndRead(ctx, newAIGatewayTestClient(t), baseURL+aiGatewayChatCompletionPath,
		dep.userClient.SessionToken(), aiGatewayChatCompletionRequest)
	require.NoError(t, after.err)
	require.Equal(t, http.StatusOK, after.status, "body: %s", after.body)
	require.Contains(t, string(after.body), "standalone gateway e2e response")
	require.Equal(t, int32(2), dep.upstreamHits.Load())
	requireAIGatewaySessions(ctx, t, dep, 2)
}

// TestAIGatewayStartE2E_RequestWhileDisconnected pins the behavior of an LLM
// request that arrives while the gateway has no DRPC connection to coderd. The
// request is parked until the connection returns rather than failing fast,
// because the pre-flight calls block in [aibridged.Server.Client] with the
// caller's context as the only bound.
func TestAIGatewayStartE2E_RequestWhileDisconnected(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	dep := setupAIGatewayDeployment(ctx, t)

	// Given: a ready gateway that then loses its connection to coderd.
	proxy := newChaosProxy(t, dep.client.URL)
	baseURL, _ := startAIGatewayCommand(ctx, t, proxy.srv.URL, dep.key)
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)
	proxy.disconnect()
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusServiceUnavailable)

	// When: a request arrives while the gateway has no connection to coderd.
	responses := make(chan aiGatewayResponse, 1)
	client := newAIGatewayTestClient(t)
	go func() {
		responses <- postChatCompletionAndRead(ctx, client, baseURL+aiGatewayChatCompletionPath,
			dep.userClient.SessionToken(), aiGatewayChatCompletionRequest)
	}()

	// Then: it does not fail fast, and it does not reach the upstream before it
	// is authorized which requires a connection to coderd.
	select {
	case result := <-responses:
		t.Fatalf("request completed while disconnected: status=%d, err=%v", result.status, result.err)
	case <-time.After(testutil.IntervalMedium):
	}
	require.Equal(t, int32(0), dep.upstreamHits.Load(), "a request must not reach the upstream before it is authorized")

	// When: coderd returns. Then: the parked request is served.
	proxy.setHealthy(true)
	result := testutil.RequireReceive(ctx, t, responses)
	require.NoError(t, result.err)
	require.Equal(t, http.StatusOK, result.status, "body: %s", result.body)
	require.Contains(t, string(result.body), "standalone gateway e2e response")
	require.Equal(t, int32(1), dep.upstreamHits.Load(), "the parked request reaches the upstream once it is authorized")
}

// readAIGatewayStreamEvent returns the payload of the next server-sent event,
// blocking until the gateway forwards it.
func readAIGatewayStreamEvent(t *testing.T, stream *bufio.Reader) string {
	t.Helper()

	for {
		line, err := stream.ReadString('\n')
		require.NoError(t, err, "read stream event")
		payload, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "data: ")
		if !ok {
			// Blank line separating events.
			continue
		}
		return payload
	}
}

// readAIGatewayStreamDelta returns the content delta of the next event.
func readAIGatewayStreamDelta(t *testing.T, stream *bufio.Reader) string {
	t.Helper()

	payload := readAIGatewayStreamEvent(t, stream)
	return gjson.Get(payload, "choices.0.delta.content").String()
}

// blockingStreamAIGatewayUpstream returns a mock upstream that starts a
// server-sent event stream, blocks until release is closed, then finishes the
// stream. It lets a test drop the DRPC connection while a request is in flight,
// after its pre-flight authorization has already succeeded and after the caller
// has received part of the response.
func blockingStreamAIGatewayUpstream(release <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(aiGatewayStreamFirstChunk))
		flusher.Flush()

		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte(aiGatewayStreamFinalChunk))
		flusher.Flush()
	}
}

// TestAIGatewayStartE2E_InFlightRequestSurvivesDisconnect covers a request that
// has already passed pre-flight authorization and had part of its response
// delivered when the DRPC connection to coderd drops. The rest of the stream
// must reach the caller instead of being torn down along with the connection.
func TestAIGatewayStartE2E_InFlightRequestSurvivesDisconnect(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	release := make(chan struct{})
	dep := setupAIGatewayDeployment(ctx, t, withAIGatewayUpstream(blockingStreamAIGatewayUpstream(release)))

	// Given: a ready gateway, and a streaming request whose first chunk the
	// caller has already received.
	proxy := newChaosProxy(t, dep.client.URL)
	baseURL, _ := startAIGatewayCommand(ctx, t, proxy.srv.URL, dep.key)
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)

	req, err := sjson.Set(aiGatewayChatCompletionRequest, "stream", true)
	require.NoError(t, err)
	resp, err := postChatCompletion(ctx, newAIGatewayTestClient(t), baseURL+aiGatewayChatCompletionPath,
		dep.userClient.SessionToken(), req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	stream := bufio.NewReader(resp.Body)
	require.Equal(t, "first half", readAIGatewayStreamDelta(t, stream))

	// When: the DRPC connection drops and the upstream finishes the stream.
	proxy.disconnect()
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusServiceUnavailable)
	close(release)

	// Then: the rest of the stream reaches the caller, in order.
	require.Equal(t, " second half", readAIGatewayStreamDelta(t, stream))
	require.Equal(t, "[DONE]", readAIGatewayStreamEvent(t, stream), "the stream must be terminated")
	require.Equal(t, int32(1), dep.upstreamHits.Load(), "the request must reach the upstream exactly once")

	// The recording RPCs that follow the response share the connection that was
	// dropped, so this interception's usage rows are expected to be lost. Only
	// the caller-visible outcome is asserted.
}

// TestAIGatewayStart_ConfigYAML verifies that a YAML file supplied via
// --config (CODER_CONFIG_PATH) configures the running standalone Gateway.
// It enables the inherited Prometheus listener through YAML and asserts that the
// listener comes up.
func TestAIGatewayStart_ConfigYAML(t *testing.T) {
	t.Parallel()

	// Fake coderd that answers 503 so the daemon keeps retrying to connect.
	coderURL := startUnreachableCoderd(t)
	configFile := filepath.Join(t.TempDir(), "config.yaml")
	err := os.WriteFile(configFile, []byte(
		"introspection:\n  prometheus:\n    enable: true\n    address: 127.0.0.1:0\n"+
			"ai_gateway:\n  actor_header_email: Authorization\n",
	), 0o600)
	require.NoError(t, err)

	ctx := testutil.Context(t, testutil.WaitShort)
	inv, _ := newCLI(t,
		"ai-gateway", "start",
		"--url", coderURL,
		"--key", "test-key",
		"--http-address", "127.0.0.1:0",
		"--config", configFile,
		"--ai-gateway-actor-header-email", "",
	)
	inv = inv.WithContext(ctx)
	inv.Environ = append(inv.Environ, serpent.EnvVar{
		Name:  "CODER_AI_GATEWAY_ACTOR_HEADER_EMAIL",
		Value: "Content-Type",
	})
	pty := ptytest.New(t).Attach(inv)
	waiter := clitest.StartWithWaiter(t, inv)

	// The Prometheus listener is only started when prometheus.enable
	// option is set which is enabled through YAML.
	promLine := pty.ExpectRegexMatch(ctx, `http server listening\s+addr=[0-9.]+:[0-9]+\s+name=prometheus`)
	matches := regexp.MustCompile(`addr=([0-9.]+:[0-9]+)`).FindStringSubmatch(promLine)
	require.Len(t, matches, 2, "prometheus address not found in startup log: %q", promLine)
	promURL := "http://" + matches[1] + "/metrics"
	requireAIGatewayStatus(ctx, t, promURL, http.StatusOK)

	waiter.Cancel()
	require.NoError(t, waiter.Wait())
}

// TestAIGatewayStart_ConfigYAML_Invalid verifies that a YAML file with an
// unknown option fails the command with a descriptive error.
func TestAIGatewayStart_ConfigYAML_Invalid(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		config  string
		wantErr string
	}{
		{"unknown option", "introspection:\n  prometheus:\n    unknown_field: true\n", `unknown option "introspection.prometheus.unknown_field"`},
		{"reserved actor header", "ai_gateway:\n  actor_header_id: Authorization\n", "reserved AI Gateway actor header name"},
		{"reserved actor email header", "ai_gateway:\n  actor_header_email: User-Agent\n", "reserved AI Gateway actor header name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			configFile := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(configFile, []byte(tc.config), 0o600))
			inv, _ := newCLI(t, "ai-gateway", "start", "--key", "test-key", "--config", configFile)
			require.ErrorContains(t, inv.Run(), tc.wantErr)
		})
	}
}

// aiGatewayRecordLog is one structured interception record read from the
// gateway's JSON log file.
type aiGatewayRecordLog struct {
	Msg    string         `json:"msg"`
	Fields map[string]any `json:"fields"`
}

// readAIGatewayRecordLogs returns the interception records the gateway process
// wrote to its JSON log. JSON logging is used rather than the terminal output
// so that assertions do not depend on line wrapping.
func readAIGatewayRecordLogs(t *testing.T, path string) []aiGatewayRecordLog {
	t.Helper()

	contents, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	var records []aiGatewayRecordLog
	scanner := bufio.NewScanner(bytes.NewReader(contents))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var line aiGatewayRecordLog
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			continue
		}
		if line.Msg != recorder.InterceptionLogMarker {
			continue
		}
		records = append(records, line)
	}
	return records
}

// requireAIGatewayRecordTypes waits until the gateway has logged an interception
// record of each wanted type, and returns every record logged.
func requireAIGatewayRecordTypes(ctx context.Context, t *testing.T, path string, want ...string) []aiGatewayRecordLog {
	t.Helper()

	var records []aiGatewayRecordLog
	require.Eventuallyf(t, func() bool {
		records = readAIGatewayRecordLogs(t, path)
		logged := make(map[string]struct{}, len(records))
		for _, record := range records {
			recordType, _ := record.Fields["record_type"].(string)
			logged[recordType] = struct{}{}
		}
		for _, recordType := range want {
			if _, ok := logged[recordType]; !ok {
				return false
			}
		}
		return true
	}, testutil.WaitLong, testutil.IntervalFast, "expected record types %v in %s", want, path)
	_ = ctx
	return records
}

// TestAIGatewayStartE2E_DisableContentRecording covers the deployment shape the
// docs recommend for keeping conversation content out of the database while
// still exporting it: the gateway process honors its own record policy, so the
// dropped records reach its log instead of coderd's tables.
func TestAIGatewayStartE2E_DisableContentRecording(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)

	// Given: a coderd whose database the test can read directly.
	db, ps := dbtestutil.NewDB(t)
	dep := setupAIGatewayDeployment(ctx, t, withAIGatewayCoderdOptions(func(opts *coderdenttest.Options) {
		opts.Database = db
		opts.Pubsub = ps
	}))

	// When: the gateway starts with content recording disabled and itself as
	// the structured logging source.
	logPath := filepath.Join(t.TempDir(), "gateway.json")
	baseURL, waiter := startAIGatewayCommand(ctx, t, dep.client.URL.String(), dep.key,
		withAIGatewayEnv("CODER_AI_GATEWAY_DISABLE_CONTENT_RECORDING", "true"),
		withAIGatewayEnv("CODER_AI_GATEWAY_STRUCTURED_LOGGING", "true"),
		withAIGatewayEnv("CODER_AI_GATEWAY_STRUCTURED_LOGGING_SOURCE", string(codersdk.AIStructuredLoggingSourceGateway)),
		withAIGatewayEnv("CODER_LOGGING_JSON", logPath),
	)
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)

	// When: a user sends an LLM request through the gateway.
	result := postChatCompletionAndRead(ctx, newAIGatewayTestClient(t), baseURL+aiGatewayChatCompletionPath,
		dep.userClient.SessionToken(), aiGatewayChatCompletionRequest)

	// Then: the request is served as usual.
	require.NoError(t, result.err)
	require.Equal(t, http.StatusOK, result.status, "body: %s", result.body)

	// Then: coderd still records the interception, so cost control is unaffected.
	sessions := requireAIGatewaySessions(ctx, t, dep, 1)
	require.Equal(t, dep.user.Username, sessions[0].Initiator.Username)

	interceptions, err := db.GetAIBridgeInterceptions(ctx)
	require.NoError(t, err)
	require.Len(t, interceptions, 1)

	require.Eventually(t, func() bool {
		tokens, err := db.GetAIBridgeTokenUsagesByInterceptionID(ctx, interceptions[0].ID)
		return err == nil && len(tokens) == 1
	}, testutil.WaitLong, testutil.IntervalFast, "token usage should still be recorded")

	// Then: the conversation content was not recorded.
	prompts, err := db.GetAIBridgeUserPromptsByInterceptionID(ctx, interceptions[0].ID)
	require.NoError(t, err)
	require.Empty(t, prompts, "prompts must not be recorded")

	// Then: the gateway exported the records coderd never received.
	records := requireAIGatewayRecordTypes(ctx, t, logPath,
		recorder.RecordTypeInterceptionStart,
		recorder.RecordTypeTokenUsage,
		recorder.RecordTypePromptUsage,
	)
	var loggedPrompt string
	for _, record := range records {
		if recordType, _ := record.Fields["record_type"].(string); recordType != recorder.RecordTypePromptUsage {
			continue
		}
		loggedPrompt, _ = record.Fields["prompt"].(string)
	}
	require.Equal(t, "standalone gateway e2e", loggedPrompt, "the dropped prompt should be exported")

	waiter.Cancel()
	require.NoError(t, waiter.Wait())
}

// TestAIGatewayStartE2E_WarnsContentNotExported covers the misconfiguration the
// option's documentation warns about: content records are dropped while coderd
// is the only emitter, so they reach neither the database nor a SIEM. Nothing
// else reports it, so the gateway must.
func TestAIGatewayStartE2E_WarnsContentNotExported(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	dep := setupAIGatewayDeployment(ctx, t)

	logPath := filepath.Join(t.TempDir(), "gateway.json")
	baseURL, waiter := startAIGatewayCommand(ctx, t, dep.client.URL.String(), dep.key,
		withAIGatewayEnv("CODER_AI_GATEWAY_DISABLE_CONTENT_RECORDING", "true"),
		withAIGatewayEnv("CODER_AI_GATEWAY_STRUCTURED_LOGGING", "true"),
		withAIGatewayEnv("CODER_LOGGING_JSON", logPath),
	)
	requireEventualAIGatewayStatus(ctx, t, baseURL+aiGatewayReadyzPath, http.StatusOK)

	require.Eventually(t, func() bool {
		contents, err := os.ReadFile(logPath)
		return err == nil && bytes.Contains(contents, []byte("content recording is disabled"))
	}, testutil.WaitLong, testutil.IntervalFast, "the gateway should warn that content records are exported nowhere")

	// Then: the gateway does not emit the records, so coderd remains the only
	// emitter the deployment configured.
	require.Empty(t, readAIGatewayRecordLogs(t, logPath))

	waiter.Cancel()
	require.NoError(t, waiter.Wait())
}
