package proxy

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/aibridge"
	"github.com/coder/coder/v2/aibridge/circuitbreaker"
	"github.com/coder/coder/v2/aibridge/client"
	"github.com/coder/coder/v2/aibridge/config"
	aibcontext "github.com/coder/coder/v2/aibridge/context"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/apidump"
	"github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/aibridge/internal/testutil/mockprovider"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/metrics"
	"github.com/coder/coder/v2/aibridge/provider"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/routing"
	"github.com/coder/coder/v2/aibridge/utils"
	codertestutil "github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

const userSecretKey = "user-secret-key"

type credentialErrorProvider struct {
	provider.Provider
	err error
}

func (p credentialErrorProvider) ResolveCredential(*http.Request) (credential.Credential, error) {
	return nil, p.err
}

// roundTripFunc adapts a function to http.RoundTripper so tests can observe
// each upstream attempt.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// trackedBody counts how often a body reaches EOF and is closed.
type trackedBody struct {
	io.Reader
	closes, eofs atomic.Int32
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF { //nolint:errorlint // Track actual stream completion.
		b.eofs.Add(1)
	}
	return n, err
}

func (b *trackedBody) Close() error {
	b.closes.Add(1)
	if closer, ok := b.Reader.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

type unreadBody struct {
	read   bool
	closed bool
}

func (b *unreadBody) Read([]byte) (int, error) {
	b.read = true
	return 0, io.ErrUnexpectedEOF
}

func (b *unreadBody) Close() error {
	b.closed = true
	return nil
}

type failingStartRecorder struct{ testutil.MockRecorder }

func (*failingStartRecorder) RecordInterception(context.Context, *recorder.InterceptionRecord) error {
	return io.ErrClosedPipe
}

// cancelOnWrite simulates a client that disconnects mid-stream: its first
// write cancels the client request with errClientGone and fails.
type cancelOnWrite struct {
	*httptest.ResponseRecorder
	cancel context.CancelCauseFunc
}

// errClientGone is the cancellation cause cancelOnWrite sets.
var errClientGone = xerrors.New("client gone")

func (w cancelOnWrite) Write([]byte) (int, error) {
	w.cancel(errClientGone)
	return 0, errClientGone
}

type blockingEndRecorder struct {
	testutil.MockRecorder
	started chan context.Context
	release chan struct{}
}

func (r *blockingEndRecorder) RecordInterceptionEnded(ctx context.Context, req *recorder.InterceptionRecordEnded) error {
	r.started <- ctx
	<-r.release
	return r.MockRecorder.RecordInterceptionEnded(ctx, req)
}

func requestWithAuth(t *testing.T, body io.Reader) *http.Request {
	t.Helper()
	ctx := aibcontext.AsActor(t.Context(), aibcontext.Actor{
		ID:       uuid.New(),
		APIKeyID: uuid.NewString(),
		Username: t.Name(),
		Email:    "actor@example.test",
	})
	req := httptest.NewRequest(http.MethodPost, "/openai/v1/chat/completions", body).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+userSecretKey)
	return req
}

// newTestForwardingHandler constructs a forwarding handler and shuts down its
// inflight gate after the test.
func newTestForwardingHandler(t *testing.T, prov provider.Provider, m *metrics.Metrics) *forwardingHandler {
	t.Helper()
	logger := slogtest.Make(t, nil)
	gate := aibridge.NewInflightGate(logger)
	t.Cleanup(func() {
		defer gate.Close()
		require.NoError(t, gate.Shutdown(codertestutil.Context(t, codertestutil.WaitLong)))
	})
	h, err := newForwardingHandler(prov, logger, m, noop.NewTracerProvider().Tracer(t.Name()), gate, &testutil.MockRecorder{})
	require.NoError(t, err)
	return h
}

// newTestPool returns a key pool that offers keys in the given order.
func newTestPool(t *testing.T, keys ...string) *keypool.Pool {
	t.Helper()
	pool, err := keypool.New("test", keys, quartz.NewMock(t), nil)
	require.NoError(t, err)
	return pool
}

// prepareAndProxy validates and reads r as start does, then forwards it outside
// the circuit breaker.
func prepareAndProxy(t *testing.T, h *forwardingHandler, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	fr := &forwardedRequest{handler: h}
	var record *recorder.InterceptionRecord
	fr.logger, record, fr.cred = h.checkRequest(w, r)
	require.NotNil(t, record, "request must pass validation")
	require.True(t, fr.readRequest(r.Context(), w, r), "request body must be readable")
	t.Cleanup(func() { _ = fr.request.Close() })
	_ = fr.forward(w)
}

func TestForwardingHandlerRejects(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("rejected requests must not call upstream")
	}))
	t.Cleanup(upstream.Close)
	prov := &mockprovider.MockProvider{
		NameStr: "test", URL: upstream.URL,
		InterceptorFunc: func(http.ResponseWriter, *http.Request, trace.Tracer) (intercept.Interceptor, error) {
			t.Error("forwarding must not create an interceptor")
			return nil, io.ErrUnexpectedEOF
		},
	}
	for _, tc := range []struct {
		name    string
		prepare func(*http.Request)
		status  int
		message string
	}{
		{name: "WebSocket", prepare: func(r *http.Request) {
			r.Method = http.MethodGet
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
		}, status: http.StatusNotImplemented, message: "WebSocket transport is not supported, use HTTP"},
		{name: "InvalidFirewall", prepare: func(r *http.Request) {
			r.Header.Set("X-Coder-Agent-Firewall-Session-Id", "not-a-uuid")
			r.Header.Set("X-Coder-Agent-Firewall-Sequence-Number", "1")
		}, status: http.StatusBadRequest, message: "invalid agent firewall headers"},
		{name: "DeclaredOversize", prepare: func(r *http.Request) {
			r.ContentLength = routing.MaxRequestBodyBytes + 1
		}, status: http.StatusRequestEntityTooLarge, message: "Request body too large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := &unreadBody{}
			req := httptest.NewRequest(http.MethodPost, "/test/messages", body)
			req = req.WithContext(aibridge.AsActor(t.Context(), aibridge.Actor{ID: uuid.New(), APIKeyID: uuid.NewString()}))
			req.Header.Set("Authorization", "Bearer user-key")
			req.Header.Set("Content-Type", "application/json")
			if tc.prepare != nil {
				tc.prepare(req)
			}
			logger := slogtest.Make(t, nil)
			gate := aibridge.NewInflightGate(logger)
			t.Cleanup(gate.Close)
			handler, err := newForwardingHandler(prov, logger, nil, noop.NewTracerProvider().Tracer(t.Name()), gate, &testutil.MockRecorder{})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			require.Equal(t, tc.status, response.Code)
			require.Contains(t, response.Body.String(), tc.message)
			require.False(t, body.read, "rejected requests must not read the request body")
			require.False(t, body.closed, "the transport owns request-body cleanup")
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			require.NoError(t, gate.Shutdown(ctx), "completed requests must release their admission")
		})
	}
}

func TestCheckRequest(t *testing.T) {
	t.Parallel()

	t.Run("Rejects", func(t *testing.T) {
		t.Parallel()
		resolutionErr := xerrors.New("credential store unavailable")
		for _, tc := range []struct {
			name           string
			prepare        func(*testing.T, *http.Request) *http.Request
			provider       func(*testing.T) provider.Provider
			status         int
			wantBody       string
			wantLogLevel   slog.Level
			wantLogMessage string
			wantLogError   error
			wantLogDetail  string
		}{
			{
				name: "WebSocket",
				prepare: func(_ *testing.T, r *http.Request) *http.Request {
					r.Method = http.MethodGet
					r.Header.Set("Connection", "Upgrade")
					r.Header.Set("Upgrade", "websocket")
					return r
				},
				status:         http.StatusNotImplemented,
				wantBody:       "WebSocket transport is not supported, use HTTP\n",
				wantLogLevel:   slog.LevelDebug,
				wantLogMessage: "rejecting unsupported WebSocket upgrade",
			},
			{
				name: "MalformedFirewallSessionID",
				prepare: func(_ *testing.T, r *http.Request) *http.Request {
					r.Header.Set("X-Coder-Agent-Firewall-Session-Id", "not-a-uuid")
					r.Header.Set("X-Coder-Agent-Firewall-Sequence-Number", "1")
					return r
				},
				status:         http.StatusBadRequest,
				wantBody:       "invalid agent firewall headers\n",
				wantLogLevel:   slog.LevelWarn,
				wantLogMessage: "rejecting request with invalid agent firewall headers",
			},
			{
				name: "FirewallMissingSequence",
				prepare: func(_ *testing.T, r *http.Request) *http.Request {
					r.Header.Set("X-Coder-Agent-Firewall-Session-Id", "e5f6a7b8-1234-5678-9abc-def012345678")
					return r
				},
				status:         http.StatusBadRequest,
				wantBody:       "invalid agent firewall headers\n",
				wantLogLevel:   slog.LevelWarn,
				wantLogMessage: "rejecting request with invalid agent firewall headers",
			},
			{
				name: "DeclaredOversize",
				prepare: func(_ *testing.T, r *http.Request) *http.Request {
					r.ContentLength = routing.MaxRequestBodyBytes + 1
					return r
				},
				status:         http.StatusRequestEntityTooLarge,
				wantBody:       fmt.Sprintf("Request body too large. The maximum allowed request body size is %dMiB.\n", routing.MaxRequestBodyBytes>>20),
				wantLogLevel:   slog.LevelDebug,
				wantLogMessage: "rejecting oversized request body",
			},
			{
				name:           "MissingActor",
				prepare:        func(t *testing.T, r *http.Request) *http.Request { return r.WithContext(t.Context()) },
				status:         http.StatusBadRequest,
				wantBody:       "no actor found\n",
				wantLogLevel:   slog.LevelWarn,
				wantLogMessage: "rejecting request without an actor",
			},
			{
				name: "MissingCredential",
				prepare: func(_ *testing.T, r *http.Request) *http.Request {
					r.Header.Del("Authorization")
					return r
				},
				status:         http.StatusForbidden,
				wantBody:       "upstream authentication unavailable: no provider credentials supplied or configured\n",
				wantLogLevel:   slog.LevelWarn,
				wantLogMessage: "failed to resolve credential",
			},
			{
				name: "MissingCopilotCredential",
				prepare: func(_ *testing.T, r *http.Request) *http.Request {
					r.Header.Del("Authorization")
					return r
				},
				provider: func(*testing.T) provider.Provider {
					return provider.NewCopilot(config.Copilot{BaseURL: "https://upstream.example.test"})
				},
				status:         http.StatusForbidden,
				wantBody:       "upstream authentication unavailable: no provider credentials supplied or configured\n",
				wantLogLevel:   slog.LevelWarn,
				wantLogMessage: "failed to resolve credential",
			},
			{
				name: "CredentialResolutionError",
				provider: func(*testing.T) provider.Provider {
					return credentialErrorProvider{
						Provider: provider.NewOpenAI(config.OpenAI{BaseURL: "https://upstream.example.test"}),
						err:      resolutionErr,
					}
				},
				status:         http.StatusInternalServerError,
				wantBody:       "upstream authentication unavailable\n",
				wantLogLevel:   slog.LevelWarn,
				wantLogMessage: "failed to resolve credential",
				wantLogError:   resolutionErr,
			},
			{
				// The upstream needs the InvokeModel wire format, whatever the credential.
				name: "InvokeModelUserKey",
				prepare: func(_ *testing.T, r *http.Request) *http.Request {
					r.URL.Path = "/bedrock/v1/messages"
					return r
				},
				provider: func(t *testing.T) provider.Provider {
					prov, err := provider.NewBedrock(t.Context(), config.Anthropic{}, config.AWSBedrock{
						Protocol: config.BedrockProtocolInvokeModel, BaseURL: "https://upstream.example.test",
						Region: "us-west-2", Model: "model", SmallFastModel: "small",
					})
					require.NoError(t, err)
					return prov
				},
				status:         http.StatusNotImplemented,
				wantBody:       "upstream protocol is not supported in proxy mode\n",
				wantLogLevel:   slog.LevelWarn,
				wantLogMessage: "rejecting unsupported upstream protocol",
				wantLogDetail:  string(config.BedrockProtocolInvokeModel),
			},
			{
				name: "UnsupportedSigning",
				prepare: func(_ *testing.T, r *http.Request) *http.Request {
					r.Header.Del("Authorization")
					return r
				},
				provider: func(t *testing.T) provider.Provider {
					prov, err := provider.NewAnthropic(t.Context(), config.Anthropic{BaseURL: "https://upstream.example.test"}, nil, &config.AWSClaudePlatform{Region: "us-west-2", WorkspaceID: "wrkspc_test"})
					require.NoError(t, err)
					return prov
				},
				status:         http.StatusNotImplemented,
				wantBody:       "upstream authentication is not supported in proxy mode\n",
				wantLogLevel:   slog.LevelWarn,
				wantLogMessage: "rejecting unsupported upstream credential",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				body := &unreadBody{}
				req := requestWithAuth(t, body)
				if tc.prepare != nil {
					req = tc.prepare(t, req)
				}
				var prov provider.Provider = provider.NewOpenAI(config.OpenAI{BaseURL: "https://upstream.example.test"})
				if tc.provider != nil {
					prov = tc.provider(t)
				}
				sink := codertestutil.NewFakeSink(t)
				h, err := newForwardingHandler(prov, sink.Logger(), nil, nil, nil, &testutil.MockRecorder{})
				require.NoError(t, err)
				response := httptest.NewRecorder()
				_, record, cred := h.checkRequest(response, req)
				require.Nil(t, record)
				require.Nil(t, cred)
				require.Equal(t, tc.status, response.Code)
				require.Equal(t, tc.wantBody, response.Body.String())
				require.False(t, body.read, "preflight must not read the request body")
				require.False(t, body.closed, "the transport owns request-body cleanup")
				entries := sink.Entries()
				require.Len(t, entries, 1)
				require.Equal(t, tc.wantLogLevel, entries[0].Level)
				require.Equal(t, tc.wantLogMessage, entries[0].Message)
				require.Contains(t, entries[0].Fields, slog.F("provider", prov.Name()))
				if tc.wantLogError != nil {
					require.Contains(t, entries[0].Fields, slog.Error(tc.wantLogError))
					require.Contains(t, entries[0].Fields, slog.F("path", req.URL.Path))
				}
				require.Contains(t, fmt.Sprint(entries[0].Fields), tc.wantLogDetail)
				require.NotContains(t, fmt.Sprint(entries), userSecretKey, "rejection logs must not include credentials")
			})
		}
	})

	t.Run("Record", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			useKeyPool bool
			wantKind   credential.Kind
			wantHint   string
		}{
			{
				name:     "BYOK",
				wantKind: credential.KindBYOK,
				wantHint: utils.MaskSecret(userSecretKey),
			},
			{
				name:       "KeyPool",
				useKeyPool: true,
				wantKind:   credential.KindCentralized,
				wantHint:   credential.HintFailoverKey,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				body := &unreadBody{}
				req := requestWithAuth(t, body)
				req.Header.Set("User-Agent", "claude-code/1.0")
				req.Header.Set("X-Coder-Agent-Firewall-Session-Id", "e5f6a7b8-1234-5678-9abc-def012345678")
				req.Header.Set("X-Coder-Agent-Firewall-Sequence-Number", "42")
				var pool *keypool.Pool
				if tc.useKeyPool {
					var err error
					pool, err = keypool.New("openai", []string{"pool-key"}, quartz.NewMock(t), nil)
					require.NoError(t, err)
					req.Header.Del("Authorization")
				}
				h := &forwardingHandler{
					provider: provider.NewOpenAI(config.OpenAI{BaseURL: "https://upstream.example.test", KeyPool: pool}),
				}
				response := httptest.NewRecorder()
				before := time.Now()
				_, record, cred := h.checkRequest(response, req)
				require.NotNil(t, record)
				require.NotNil(t, cred)
				id, err := uuid.Parse(record.ID)
				require.NoError(t, err)
				require.NotEqual(t, uuid.Nil, id)
				require.WithinRange(t, record.StartedAt, before, time.Now())
				require.Equal(t, time.UTC, record.StartedAt.Location())
				require.Equal(t, tc.wantKind, cred.Kind())
				require.Equal(t, tc.wantKind, record.CredentialKind)
				require.Equal(t, tc.wantHint, record.CredentialHint)
				require.Equal(t, aibcontext.ActorIDFromContext(req.Context()), record.InitiatorID)
				require.Equal(t, recorder.Metadata{"Username": t.Name()}, record.Metadata)
				require.Equal(t, "openai", record.ProviderName)
				require.Equal(t, config.ProviderOpenAI, record.Provider)
				require.Equal(t, string(client.ClaudeCode), record.Client)
				require.Equal(t, req.UserAgent(), record.UserAgent)
				require.Equal(t, new("e5f6a7b8-1234-5678-9abc-def012345678"), record.AgentFirewallSessionID)
				require.Equal(t, new(int32(42)), record.AgentFirewallSequenceNumber)
				require.False(t, body.read)
				require.False(t, body.closed)
			})
		}
	})
}

func TestForwardingHandlerOpenCircuit(t *testing.T) {
	t.Parallel()

	cfg := config.DefaultCircuitBreaker()
	cfg.FailureThreshold = 1
	cfg.Timeout = time.Hour
	prov := provider.NewOpenAI(config.OpenAI{CircuitBreaker: &cfg})
	logger := slogtest.Make(t, nil)
	gate := aibridge.NewInflightGate(logger)
	rec := &testutil.MockRecorder{}
	t.Cleanup(func() {
		defer gate.Close()
		require.NoError(t, gate.Shutdown(codertestutil.Context(t, codertestutil.WaitLong)))
		starts := rec.RecordedInterceptions()
		require.Len(t, starts, 1)
		end := rec.RecordedInterceptionEnd(starts[0].ID)
		require.NotNil(t, end)
		require.Equal(t, recorder.ErrorTypeServerError, end.ErrorType)
	})
	handler, err := newForwardingHandler(prov, logger, nil, noop.NewTracerProvider().Tracer(t.Name()), gate, rec)
	require.NoError(t, err)
	const route = "/v1/responses"
	require.NoError(t, handler.breaker.Execute(route, "", httptest.NewRecorder(), func(w http.ResponseWriter) error {
		w.WriteHeader(http.StatusServiceUnavailable)
		return nil
	}))

	for _, tc := range []struct {
		name         string
		websocket    bool
		noCredential bool
		status       int
	}{
		{
			name:   "OpenCircuit",
			status: http.StatusServiceUnavailable,
		},
		{
			name:      "ValidationBeforeCircuit",
			websocket: true,
			status:    http.StatusNotImplemented,
		},
		{
			name:         "CredentialBeforeCircuit",
			noCredential: true,
			status:       http.StatusForbidden,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, prov.RoutePrefix()+"/responses", strings.NewReader("{}"))
			req = req.WithContext(aibridge.AsActor(t.Context(), aibridge.Actor{ID: uuid.New(), APIKeyID: uuid.NewString()}))
			req.Header.Set("Authorization", "Bearer user-key")
			if tc.noCredential {
				req.Header.Del("Authorization")
			}
			if tc.websocket {
				req.Method = http.MethodGet
				req.Header.Set("Connection", "Upgrade")
				req.Header.Set("Upgrade", "websocket")
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			require.Equal(t, tc.status, response.Code)
			if tc.status == http.StatusServiceUnavailable {
				require.Contains(t, response.Body.String(), circuitbreaker.ErrCircuitOpen.Error())
			}
		})
	}
}

// Forwarding replaces the route prefix with the provider base URL and keeps the
// client's escaped path and raw query bytes.
func TestForwardingRewritesURL(t *testing.T) {
	t.Parallel()
	requestURI := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requestURI <- r.RequestURI
	}))
	t.Cleanup(upstream.Close)
	h := newTestForwardingHandler(t, provider.NewOpenAI(config.OpenAI{BaseURL: upstream.URL + "/base?configured=1"}), nil)
	req := requestWithAuth(t, nil)
	req.URL.Path = "/openai/v1/models/a/b"
	req.URL.RawPath = "/openai/v1/models/a%2Fb"
	req.URL.RawQuery = "raw=a;b"

	response := httptest.NewRecorder()
	prepareAndProxy(t, h, response, req)
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "/base/models/a%2Fb?configured=1&raw=a;b", codertestutil.RequireReceive(codertestutil.Context(t, codertestutil.WaitShort), t, requestURI))
}

// The client's Accept-Encoding never reaches upstream. The transport negotiates
// gzip and decodes it, so the client receives an uncompressed body.
func TestForwardingDecodesResponses(t *testing.T) {
	t.Parallel()
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	_, err := gz.Write([]byte("raw response"))
	require.NoError(t, err)
	require.NoError(t, gz.Close())

	for _, tc := range []struct {
		name     string
		encoding string
	}{
		{name: "NoClientEncoding"}, // gzip is the default for Go clients
		{name: "ClientBrotli", encoding: "br"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			encoding := make(chan string, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				encoding <- r.Header.Get("Accept-Encoding")
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(compressed.Bytes())
			}))
			t.Cleanup(upstream.Close)
			h := newTestForwardingHandler(t, provider.NewOpenAI(config.OpenAI{BaseURL: upstream.URL}), nil)
			req := requestWithAuth(t, nil)
			if tc.encoding != "" {
				req.Header.Set("Accept-Encoding", tc.encoding)
			}

			response := httptest.NewRecorder()
			prepareAndProxy(t, h, response, req)
			require.Equal(t, http.StatusOK, response.Code)
			require.Equal(t, "gzip", codertestutil.RequireReceive(codertestutil.Context(t, codertestutil.WaitShort), t, encoding))
			require.Equal(t, "raw response", response.Body.String())
			require.Empty(t, response.Header().Get("Content-Encoding"))
		})
	}
}

// Forwarding dumps each upstream exchange under the provider's API dump
// directory. The apidump package owns the dump contents and redaction.
func TestForwardingAPIDump(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(upstream.Close)
	dumpDir := t.TempDir()
	h := newTestForwardingHandler(t, provider.NewOpenAI(config.OpenAI{BaseURL: upstream.URL, APIDumpDir: dumpDir}), nil)

	response := httptest.NewRecorder()
	prepareAndProxy(t, h, response, requestWithAuth(t, nil))
	require.Equal(t, http.StatusOK, response.Code)
	for _, suffix := range []string{apidump.SuffixRequest, apidump.SuffixResponse} {
		files, err := filepath.Glob(filepath.Join(dumpDir, "openai", "passthrough", "*"+suffix))
		require.NoError(t, err)
		require.Len(t, files, 1, suffix)
	}
}

// Forwarding sends the BYOK credential the provider resolved, in the header it
// came from. A BYOK key failure reaches the client without falling back to
// pooled keys.
func TestForwardingProviderCredentials(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		provider func(t *testing.T, baseURL string, pool *keypool.Pool) provider.Provider
		// header is added to the request's BYOK Authorization header.
		header   http.Header
		wantAuth http.Header
	}{
		{
			name: "OpenAIConnectionAuth",
			provider: func(_ *testing.T, baseURL string, pool *keypool.Pool) provider.Provider {
				return provider.NewOpenAI(config.OpenAI{BaseURL: baseURL, KeyPool: pool})
			},
			// ReverseProxy removes headers nominated by Connection.
			// Handler must restore the BYOK credential.
			header:   http.Header{"Connection": {"Authorization"}},
			wantAuth: http.Header{"Authorization": {"Bearer " + userSecretKey}},
		},
		{
			name: "AnthropicAPIKey",
			provider: func(t *testing.T, baseURL string, pool *keypool.Pool) provider.Provider {
				prov, err := provider.NewAnthropic(t.Context(), config.Anthropic{BaseURL: baseURL, KeyPool: pool}, nil, nil)
				require.NoError(t, err)
				return prov
			},
			// Anthropic prefers X-Api-Key, Authorization header is dropped.
			header:   http.Header{"X-Api-Key": {"anthropic-secret-key"}},
			wantAuth: http.Header{"X-Api-Key": {"anthropic-secret-key"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			received := make(chan http.Header, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received <- r.Header.Clone()
				w.WriteHeader(http.StatusUnauthorized)
			}))
			t.Cleanup(upstream.Close)
			pool := newTestPool(t, "pool-secret-key")
			prov := tc.provider(t, upstream.URL, pool)
			req := requestWithAuth(t, nil)
			req.URL.Path = prov.RoutePrefix() + "/messages"
			for name, values := range tc.header {
				req.Header[name] = values
			}
			h := newTestForwardingHandler(t, prov, nil)

			response := httptest.NewRecorder()
			prepareAndProxy(t, h, response, req)
			require.Equal(t, []keypool.KeyState{keypool.KeyStateValid}, pool.PoolState(), "BYOK requests must not use pooled keys")
			require.Equal(t, http.StatusUnauthorized, response.Code)
			got := codertestutil.RequireReceive(codertestutil.Context(t, codertestutil.WaitShort), t, received)
			for _, header := range []string{"Authorization", "X-Api-Key"} {
				require.Equal(t, tc.wantAuth.Values(header), got.Values(header), header)
			}
		})
	}
}

// Providers that adjust upstream requests themselves apply to forwarded
// requests after key failover selects a pooled key. Claude Platform sets its
// configured workspace.
func TestForwardingProviderTransport(t *testing.T) {
	t.Parallel()
	received := make(chan http.Header, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received <- r.Header.Clone()
	}))
	t.Cleanup(upstream.Close)
	prov, err := provider.NewAnthropic(t.Context(), config.Anthropic{BaseURL: upstream.URL, KeyPool: newTestPool(t, "pool-secret-key")}, nil, &config.AWSClaudePlatform{Region: "us-west-2", BaseURL: upstream.URL, WorkspaceID: "wrkspc_config"})
	require.NoError(t, err)
	h := newTestForwardingHandler(t, prov, nil)
	req := requestWithAuth(t, nil)
	req.URL.Path = prov.RoutePrefix() + "/messages"
	req.Header.Del("Authorization")

	response := httptest.NewRecorder()
	prepareAndProxy(t, h, response, req)
	require.Equal(t, http.StatusOK, response.Code)
	got := codertestutil.RequireReceive(codertestutil.Context(t, codertestutil.WaitShort), t, received)
	require.Equal(t, "wrkspc_config", got.Get("Anthropic-Workspace-Id"))
	require.Equal(t, "pool-secret-key", got.Get("X-Api-Key"), "request signing must not replace the pooled key")
}

// Per-request proxies share the handler's transport.
func TestForwardingReusesUpstreamConnection(t *testing.T) {
	t.Parallel()
	type upstreamRequest struct{ auth, remoteAddr string }
	requests := make(chan upstreamRequest, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests <- upstreamRequest{auth: r.Header.Get("Authorization"), remoteAddr: r.RemoteAddr}
	}))
	t.Cleanup(upstream.Close)
	h := newTestForwardingHandler(t, provider.NewOpenAI(config.OpenAI{BaseURL: upstream.URL}), nil)

	ctx := codertestutil.Context(t, codertestutil.WaitShort)
	send := func(key string) string {
		t.Helper()
		req := requestWithAuth(t, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		response := httptest.NewRecorder()
		prepareAndProxy(t, h, response, req)
		require.Equal(t, http.StatusOK, response.Code)
		got := codertestutil.RequireReceive(ctx, t, requests)
		require.Equal(t, "Bearer "+key, got.auth, "each request must use its own credential")
		return got.remoteAddr
	}
	first := send("first-key")
	require.Equal(t, first, send("second-key"), "per-request proxies must reuse the upstream connection")
}

// Centralized requests move to the next key after a key failure. The retry
// replays the whole decoded and rewritten body even when the first attempt read
// only part of it. The rejected response is drained and closed without reaching
// the client.
func TestForwardingFailoverRetry(t *testing.T) {
	t.Parallel()
	const prefix = `{"model":"gpt-test","stream":true,"stream_options":{"include_usage":true},`
	const suffix = `"messages":[{"role":"user","content":"hi"}]}`
	const requestBody = `{"model":"gpt-test","stream":true,"stream_options":{"include_usage":false},` + suffix
	const responseBody = "data: [DONE]\n\n"
	prov := provider.NewOpenAI(config.OpenAI{BaseURL: "https://upstream.example.test", KeyPool: newTestPool(t, "first-key", "second-key")})
	h := newTestForwardingHandler(t, prov, nil)
	rejected := &trackedBody{Reader: strings.NewReader("rejected key")}
	var auth []string
	h.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		auth = append(auth, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Values("Content-Encoding"))
		assert.EqualValues(t, len(prefix+suffix), r.ContentLength)
		if len(auth) == 1 {
			chunk := make([]byte, len(prefix))
			_, err := io.ReadFull(r.Body, chunk)
			assert.NoError(t, err)
			assert.Equal(t, prefix, string(chunk), "the first attempt must send the rewritten body")
			return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: rejected}, nil
		}
		payload, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, prefix+suffix, string(payload), "the retry must replay the whole rewritten body")
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(responseBody))}, nil
	})
	req := newRequest(t, prov, "/chat/completions", bytes.NewReader(gzipRequestBody(t, requestBody)))
	req.Header.Set("Content-Encoding", "gzip")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)

	require.Equal(t, []string{"Bearer first-key", "Bearer second-key"}, auth)
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, responseBody, response.Body.String())
	require.EqualValues(t, 1, rejected.eofs.Load(), "rejected responses must be drained")
	require.EqualValues(t, 1, rejected.closes.Load(), "rejected responses must be closed")
}

// newRequest returns a request to given route without BYOK auth.
func newRequest(t *testing.T, prov provider.Provider, route string, body io.Reader) *http.Request {
	t.Helper()
	req := requestWithAuth(t, body)
	req.URL.Path = prov.RoutePrefix() + route
	req.Header.Del("Authorization")
	return req
}

// Routes with an extractor read the request before recording its start, then
// forward the bytes the extractor returns. Response facts are recorded with the
// interception ID and end time, and a decoded error response classifies the
// end. Extraction failures only lose facts.
func TestForwardingExtraction(t *testing.T) {
	t.Parallel()
	const blockingRequest = `{"model":"claude-test","messages":[{"role":"user","content":"hi"}]}`
	anthropicProvider := func(t *testing.T) provider.Provider {
		prov, err := provider.NewAnthropic(t.Context(), config.Anthropic{BaseURL: "https://upstream.example.test", KeyPool: newTestPool(t, "centralized-key")}, nil, nil)
		require.NoError(t, err)
		return prov
	}
	openAIProvider := func(t *testing.T) provider.Provider {
		return provider.NewOpenAI(config.OpenAI{BaseURL: "https://upstream.example.test", KeyPool: newTestPool(t, "centralized-key")})
	}
	for _, tc := range []struct {
		name     string
		provider func(t *testing.T) provider.Provider
		route    string
		body     string
		// wantForwarded is the body forwarded upstream. Empty means body.
		wantForwarded string
		// status, contentType, and response describe the upstream response.
		// upstreamErr, when set, fails the upstream body after response.
		status      int
		contentType string
		response    string
		upstreamErr error
		wantModel   string
		wantPrompts []recorder.PromptUsageRecord
		wantTokens  []recorder.TokenUsageRecord
		wantError   recorder.ErrorType
		wantMessage string
	}{
		{
			name:      "MessagesRequest",
			provider:  anthropicProvider,
			route:     "/v1/messages",
			body:      `{"model":"claude-test","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			status:    http.StatusOK,
			wantModel: "claude-test",
		},
		{
			name:      "ChatCompletionsRequest",
			provider:  openAIProvider,
			route:     "/chat/completions",
			body:      `{"model":"gpt-test","messages":[{"role":"user","content":"hi"}]}`,
			status:    http.StatusOK,
			wantModel: "gpt-test",
		},
		{
			name:          "StreamingChatCompletionsRequest",
			provider:      openAIProvider,
			route:         "/chat/completions",
			body:          `{"model":"gpt-test","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			wantForwarded: `{"model":"gpt-test","stream":true,"messages":[{"role":"user","content":"hi"}],"stream_options":{"include_usage":true}}`,
			status:        http.StatusOK,
			wantModel:     "gpt-test",
		},
		{
			name:      "ResponsesRequest",
			provider:  openAIProvider,
			route:     "/responses",
			body:      `{"model":"gpt-test","stream":true,"input":"hi"}`,
			status:    http.StatusOK,
			wantModel: "gpt-test",
		},
		{
			name:     "InvalidJSON",
			provider: anthropicProvider,
			route:    "/v1/messages",
			body:     `not JSON`,
			status:   http.StatusOK,
		},
		{
			name:        "BlockingResponse",
			provider:    anthropicProvider,
			route:       "/v1/messages",
			body:        blockingRequest,
			status:      http.StatusOK,
			contentType: "application/json",
			response:    `{"id":"msg_1","model":"claude-test-1","usage":{"input_tokens":3,"output_tokens":5}}`,
			wantModel:   "claude-test",
			wantPrompts: []recorder.PromptUsageRecord{{MsgID: "msg_1", Prompt: "hi"}},
			wantTokens:  []recorder.TokenUsageRecord{{MsgID: "msg_1", ProviderModel: "claude-test-1", Input: 3, Output: 5}},
		},
		{
			name:        "RetainsFactsOnExtractionError",
			provider:    anthropicProvider,
			route:       "/v1/messages",
			body:        blockingRequest,
			status:      http.StatusOK,
			contentType: "text/event-stream",
			response: "event: message_start\n" +
				`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-test","usage":{"output_tokens":1}}}` + "\n\n" +
				"event: message_delta\n" + `data: {"type":"message_delta","usage":{"output_tokens":5}}` + "\n\n" +
				strings.Repeat("event: message_stop\n"+`data: {"type":"message_stop"}`+"\n\n", 2),
			wantModel:   "claude-test",
			wantPrompts: []recorder.PromptUsageRecord{{MsgID: "msg_1", Prompt: "hi"}},
			wantTokens:  []recorder.TokenUsageRecord{{MsgID: "msg_1", ProviderModel: "claude-test", Output: 5}},
		},
		{
			name:        "Overloaded",
			provider:    anthropicProvider,
			route:       "/v1/messages",
			body:        blockingRequest,
			status:      529,
			contentType: "application/json",
			response:    `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
			wantModel:   "claude-test",
			wantError:   recorder.ErrorTypeOverloaded,
			wantMessage: "Overloaded",
		},
		{
			// JSON without the Messages error envelope is classified by status
			// and recorded raw.
			name:        "ErrorWithoutEnvelope",
			provider:    anthropicProvider,
			route:       "/v1/messages",
			body:        blockingRequest,
			status:      http.StatusBadGateway,
			contentType: "application/json",
			response:    `{"detail":"bad gateway"}`,
			wantModel:   "claude-test",
			wantError:   recorder.ErrorTypeServerError,
			wantMessage: `{"detail":"bad gateway"}`,
		},
		{
			// An upstream failure partway through the body leaves a partial
			// capture: no facts are recorded and the end keeps the forward
			// error.
			name:        "PartialResponse",
			provider:    anthropicProvider,
			route:       "/v1/messages",
			body:        blockingRequest,
			status:      http.StatusOK,
			contentType: "application/json",
			response:    `{"id":"msg_1","model":"claude-test-1","usage":{"input_tokens":3`,
			upstreamErr: io.ErrUnexpectedEOF,
			wantModel:   "claude-test",
			wantError:   recorder.ErrorTypeUnknown,
			wantMessage: io.ErrUnexpectedEOF.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			prov := tc.provider(t)
			h := newTestForwardingHandler(t, prov, nil)
			rec := &testutil.MockRecorder{}
			h.recorder = rec
			var forwarded []string
			h.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				assert.Len(t, rec.RecordedInterceptions(), 1, "the start must be recorded before contacting upstream")
				payload, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.EqualValues(t, len(payload), r.ContentLength)
				if tc.wantForwarded != "" {
					assert.Empty(t, r.Header.Get("Content-Digest"))
				} else {
					assert.Equal(t, "original", r.Header.Get("Content-Digest"))
				}
				forwarded = append(forwarded, string(payload))
				header := http.Header{}
				if tc.contentType != "" {
					header.Set("Content-Type", tc.contentType)
				}
				var upstream io.Reader = strings.NewReader(tc.response)
				if tc.upstreamErr != nil {
					upstream = io.MultiReader(upstream, readerFunc(func([]byte) (int, error) { return 0, tc.upstreamErr }))
				}
				return &http.Response{StatusCode: tc.status, Header: header, Body: io.NopCloser(upstream)}, nil
			})
			req := newRequest(t, prov, tc.route, strings.NewReader(tc.body))
			req.Header.Set("Content-Digest", "original")
			response := httptest.NewRecorder()
			h.ServeHTTP(response, req)
			require.NoError(t, h.inflight.Shutdown(codertestutil.Context(t, codertestutil.WaitLong)))

			require.Equal(t, "original", req.Header.Get("Content-Digest"))
			require.Equal(t, tc.status, response.Code)
			require.Equal(t, tc.response, response.Body.String(), "extraction must not alter the forwarded response")
			require.Equal(t, []string{cmp.Or(tc.wantForwarded, tc.body)}, forwarded, "extraction must not alter the forwarded bytes beyond the rewrite")
			starts := rec.RecordedInterceptions()
			require.Len(t, starts, 1)
			require.Equal(t, tc.wantModel, starts[0].Model)
			end := rec.RecordedInterceptionEnd(starts[0].ID)
			require.NotNil(t, end)
			require.Equal(t, tc.wantError, end.ErrorType)
			require.Equal(t, tc.wantMessage, end.ErrorMessage)

			// Response records are stamped with the interception and its end.
			var prompts []recorder.PromptUsageRecord
			for _, prompt := range rec.RecordedPromptUsages() {
				require.Equal(t, starts[0].ID, prompt.InterceptionID)
				require.Equal(t, end.EndedAt, prompt.CreatedAt)
				prompt.InterceptionID = ""
				prompt.CreatedAt = time.Time{}
				prompts = append(prompts, *prompt)
			}
			require.Equal(t, tc.wantPrompts, prompts)
			var tokens []recorder.TokenUsageRecord
			for _, usage := range rec.RecordedTokenUsages() {
				require.Equal(t, starts[0].ID, usage.InterceptionID)
				require.Equal(t, end.EndedAt, usage.CreatedAt)
				usage.InterceptionID = ""
				usage.CreatedAt = time.Time{}
				tokens = append(tokens, *usage)
			}
			require.Equal(t, tc.wantTokens, tokens)
		})
	}
}

func gzipRequestBody(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, err := io.WriteString(w, body)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func TestForwardingEncodedRequest(t *testing.T) {
	t.Parallel()
	const streaming = `{"model":"gpt-test", "stream":true,"extra":42,"messages":[{"role":"user","content":"hi"}]}`
	const withUsage = `{"model":"gpt-test", "stream":true,"extra":42,"messages":[{"role":"user","content":"hi"}],"stream_options":{"include_usage":true}}`
	const blocking = `{"model":"gpt-test","metadata":{"user_id":"user_abc_session_body"},"messages":[{"role":"user","content":"hi"}]}`
	const invalidStreamOptions = `{"model":"gpt-test","stream":true,"stream_options":"usage","messages":[{"role":"user","content":"hi"}]}`
	var zstdBody, brBody, deflateBody bytes.Buffer
	zw, err := zstd.NewWriter(&zstdBody)
	require.NoError(t, err)
	for _, w := range []io.WriteCloser{zw, brotli.NewWriter(&brBody), zlib.NewWriter(&deflateBody)} {
		_, err := io.WriteString(w, streaming)
		require.NoError(t, err)
		require.NoError(t, w.Close())
	}

	for _, tc := range []struct {
		name          string
		encodings     []string
		wire          []byte
		sessionHeader string
		wantSession   *string
		wantModel     string
		wantForwarded []byte
		rejectStatus  int
	}{
		{name: "Blocking", encodings: []string{"GZip"}, wire: gzipRequestBody(t, blocking), wantModel: "gpt-test", wantSession: new("body"), wantForwarded: []byte(blocking)},
		{name: "AlreadyIncludesUsage", encodings: []string{"gzip"}, wire: gzipRequestBody(t, withUsage), sessionHeader: "header", wantSession: new("header"), wantModel: "gpt-test", wantForwarded: []byte(withUsage)},
		{name: "RewriteGzip", encodings: []string{"GZip"}, wire: gzipRequestBody(t, streaming), wantModel: "gpt-test", wantForwarded: []byte(withUsage)},
		{name: "RewriteZstd", encodings: []string{"zstd"}, wire: zstdBody.Bytes(), wantModel: "gpt-test", wantForwarded: []byte(withUsage)},
		{name: "RewriteBrotli", encodings: []string{"br"}, wire: brBody.Bytes(), wantModel: "gpt-test", wantForwarded: []byte(withUsage)},
		{name: "RewriteDeflate", encodings: []string{"deflate"}, wire: deflateBody.Bytes(), wantModel: "gpt-test", wantForwarded: []byte(withUsage)},
		// The model and rewrite still apply even when prompt extraction fails.
		{
			name:          "MissingMessages",
			encodings:     []string{"gzip"},
			wire:          gzipRequestBody(t, `{"model":"gpt-test","stream":true}`),
			wantModel:     "gpt-test",
			wantForwarded: []byte(`{"model":"gpt-test","stream":true,"stream_options":{"include_usage":true}}`),
		},
		{
			name:          "InvalidStreamOptions",
			encodings:     []string{"gzip"},
			wire:          gzipRequestBody(t, invalidStreamOptions),
			wantModel:     "gpt-test",
			wantForwarded: []byte(invalidStreamOptions),
		},
		{name: "Unsupported", encodings: []string{"compress"}, wire: []byte(streaming), rejectStatus: http.StatusUnsupportedMediaType},
		{name: "Corrupt", encodings: []string{"gzip"}, wire: []byte(streaming), rejectStatus: http.StatusBadRequest},
		{name: "Stacked", encodings: []string{"gzip", "br"}, wire: gzipRequestBody(t, streaming), rejectStatus: http.StatusUnsupportedMediaType},
		{
			name:         "DecodedTooLarge",
			encodings:    []string{"gzip"},
			wire:         gzipRequestBody(t, streaming+strings.Repeat(" ", routing.MaxRequestBodyBytes)),
			rejectStatus: http.StatusRequestEntityTooLarge,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newTestForwardingHandler(t, provider.NewOpenAI(config.OpenAI{BaseURL: "https://upstream.example.test"}), nil)
			rec := &testutil.MockRecorder{}
			h.recorder = rec
			const reply = `{"id":"msg_1","model":"upstream-model","usage":{"completion_tokens":5}}`
			h.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				if tc.rejectStatus != 0 {
					t.Error("rejected requests must not call upstream")
					return nil, io.ErrUnexpectedEOF
				}
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Empty(t, r.Header.Values("Content-Encoding"))
				assert.Empty(t, r.Header.Get("Repr-Digest"))
				assert.NotContains(t, r.Trailer, "Content-Digest")
				assert.Equal(t, tc.wantForwarded, body)
				assert.Equal(t, "keep", r.Trailer.Get("X-Trailer"))
				assert.EqualValues(t, len(body), r.ContentLength)
				require.NotNil(t, r.GetBody)
				replay, err := r.GetBody()
				require.NoError(t, err)
				defer replay.Close()
				replayed, err := io.ReadAll(replay)
				assert.NoError(t, err)
				assert.Equal(t, body, replayed)
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(reply))}, nil
			})
			req := requestWithAuth(t, bytes.NewReader(tc.wire))
			req.Header["Content-Encoding"] = slices.Clone(tc.encodings)
			req.Header.Set("Repr-Digest", "original")
			req.Trailer = http.Header{"Content-Digest": {"original"}, "X-Trailer": {"keep"}}
			req.Header.Set("User-Agent", "claude-cli/2.0.67")
			if tc.sessionHeader != "" {
				req.Header.Set("X-Claude-Code-Session-Id", tc.sessionHeader)
			}
			response := httptest.NewRecorder()
			h.ServeHTTP(response, req)
			require.NoError(t, h.inflight.Shutdown(codertestutil.Context(t, codertestutil.WaitLong)))

			require.Equal(t, tc.encodings, req.Header.Values("Content-Encoding"))
			require.Equal(t, "original", req.Trailer.Get("Content-Digest"))
			starts := rec.RecordedInterceptions()
			if tc.rejectStatus != 0 {
				require.Equal(t, tc.rejectStatus, response.Code)
				require.Empty(t, starts, "rejected requests must not record an interception")
				return
			}
			require.Equal(t, http.StatusOK, response.Code)
			require.Equal(t, reply, response.Body.String())
			require.Len(t, starts, 1)
			require.Equal(t, tc.wantModel, starts[0].Model)
			require.Equal(t, tc.wantSession, starts[0].ClientSessionID)
			tokens := rec.RecordedTokenUsages()
			require.Len(t, tokens, 1)
			require.EqualValues(t, 5, tokens[0].Output)
		})
	}
}

// Extractors get the request scoped logger and context, not the
// provider's logger, for both the request and response processing.
// Fragile, but checking logs is simplest to verify that.
func TestForwardingExtractionUsesRequestLoggerAndContext(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		provider    func(t *testing.T) provider.Provider
		route       string
		body        string
		contentType string
		wantMessage string
	}{
		{
			name: "Request",
			provider: func(*testing.T) provider.Provider {
				return provider.NewOpenAI(config.OpenAI{BaseURL: "https://upstream.example.test"})
			},
			route:       "/responses",
			body:        `{"model":"gpt-test","input":[{"role":"user","content":[{"type":"input_text","text":42}]}]}`,
			contentType: "application/json",
			wantMessage: "unexpected input content array element text type: Number",
		},
		{
			name: "Response",
			provider: func(t *testing.T) provider.Provider {
				prov, err := provider.NewAnthropic(t.Context(), config.Anthropic{BaseURL: "https://upstream.example.test"}, nil, nil)
				require.NoError(t, err)
				return prov
			},
			route:       "/v1/messages",
			body:        `{"model":"claude-test","messages":[{"role":"user","content":"hi"}]}`,
			wantMessage: "failed to determine response format; using request stream flag",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			prov := tc.provider(t)
			h := newTestForwardingHandler(t, prov, nil)
			sink := codertestutil.NewFakeSink(t)
			h.logger = sink.Logger()
			rec := &testutil.MockRecorder{}
			h.recorder = rec
			h.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				_, err := io.Copy(io.Discard, r.Body)
				header := http.Header{}
				if tc.contentType != "" {
					header.Set("Content-Type", tc.contentType)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(`{}`))}, err
			})
			req := requestWithAuth(t, strings.NewReader(tc.body))
			req.URL.Path = prov.RoutePrefix() + tc.route
			h.ServeHTTP(httptest.NewRecorder(), req)
			require.NoError(t, h.inflight.Shutdown(codertestutil.Context(t, codertestutil.WaitLong)))

			starts := rec.RecordedInterceptions()
			require.Len(t, starts, 1)
			// path and initiator_id come from the request's logger,
			// interception_id from its context.
			wantFields := []slog.Field{
				slog.F("path", req.URL.Path),
				slog.F("initiator_id", aibcontext.ActorIDFromContext(req.Context())),
				slog.F("interception_id", starts[0].ID),
			}
			entries := sink.Entries()
			matches := func(e slog.SinkEntry) bool {
				if e.Message != tc.wantMessage {
					return false
				}
				for _, field := range wantFields {
					if !slices.Contains(e.Fields, field) {
						return false
					}
				}
				return true
			}
			require.True(t, slices.ContainsFunc(entries, matches), "no %q entry with fields %v in %v", tc.wantMessage, wantFields, entries)
		})
	}
}

func TestForwardingRecordingDoesNotBlockResponse(t *testing.T) {
	t.Parallel()
	h := newTestForwardingHandler(t, provider.NewOpenAI(config.OpenAI{BaseURL: "https://upstream.example.test"}), nil)
	rec := &blockingEndRecorder{started: make(chan context.Context, 1), release: make(chan struct{})}
	unblock := sync.OnceFunc(func() { close(rec.release) })
	t.Cleanup(unblock)
	h.recorder = rec
	h.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		_, err := io.Copy(io.Discard, r.Body)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("ok"))}, err
	})
	req := requestWithAuth(t, strings.NewReader("{}"))
	response := httptest.NewRecorder()
	returned := make(chan struct{})
	before := time.Now()
	go func() {
		defer close(returned)
		h.ServeHTTP(response, req)
	}()
	codertestutil.TryReceive(codertestutil.Context(t, codertestutil.WaitShort), t, returned)
	after := time.Now()
	require.Equal(t, "ok", response.Body.String())
	recordCtx := codertestutil.RequireReceive(codertestutil.Context(t, codertestutil.WaitShort), t, rec.started)
	require.NoError(t, recordCtx.Err(), "handler return must not cancel recording")
	deadline, ok := recordCtx.Deadline()
	require.True(t, ok)
	require.WithinRange(t, deadline, before.Add(recorder.DefaultAsyncTimeout), time.Now().Add(recorder.DefaultAsyncTimeout))

	shutdownCtx, stop := context.WithCancel(t.Context())
	stop()
	require.ErrorIs(t, h.inflight.Shutdown(shutdownCtx), context.Canceled, "recording must retain admission")
	unblock()
	require.NoError(t, h.inflight.Shutdown(codertestutil.Context(t, codertestutil.WaitLong)))
	starts := rec.RecordedInterceptions()
	require.Len(t, starts, 1)
	end := rec.RecordedInterceptionEnd(starts[0].ID)
	require.NotNil(t, end)
	require.WithinRange(t, end.EndedAt, before, after)
}

// Forwarding records the interception start before contacting upstream and its
// end before releasing admission. Both records are compared in full.
func TestForwardingRecordsInterception(t *testing.T) {
	t.Parallel()
	const (
		userAgent  = "codex_cli_rs/0.87.0 (Mac OS 26.2.0; arm64)"
		firewallID = "e5f6a7b8-1234-5678-9abc-def012345678"
	)
	for _, tc := range []struct {
		name           string
		pooled         bool
		failStart      bool
		transportError bool
		readError      bool
		abort          bool
		// cancel disconnects the client once response bytes reach it.
		cancel   bool
		statuses []int
		// body is the upstream response body.
		body        string
		wantStatus  int
		wantError   recorder.ErrorType
		wantMessage string
		wantHint    string
	}{
		{
			name:       "Success",
			statuses:   []int{http.StatusOK},
			wantStatus: http.StatusOK,
			wantHint:   utils.MaskSecret(userSecretKey),
		},
		{
			name:        "UpstreamBadRequest",
			statuses:    []int{http.StatusBadRequest},
			body:        `{"error":{"message":"invalid model"}}`,
			wantStatus:  http.StatusBadRequest,
			wantError:   recorder.ErrorTypeBadRequest,
			wantMessage: "invalid model",
			wantHint:    utils.MaskSecret(userSecretKey),
		},
		{
			name:        "UpstreamUnauthorized",
			statuses:    []int{http.StatusUnauthorized},
			body:        `{"error":{"message":"invalid api key"}}`,
			wantStatus:  http.StatusUnauthorized,
			wantError:   recorder.ErrorTypeUnauthorized,
			wantMessage: "invalid api key",
			wantHint:    utils.MaskSecret(userSecretKey),
		},
		{
			name:        "UpstreamRateLimited",
			statuses:    []int{http.StatusTooManyRequests},
			body:        `{"error":{"message":"rate limited"}}`,
			wantStatus:  http.StatusTooManyRequests,
			wantError:   recorder.ErrorTypeRateLimited,
			wantMessage: "rate limited",
			wantHint:    utils.MaskSecret(userSecretKey),
		},
		{
			name:       "UpstreamServerError",
			statuses:   []int{http.StatusInternalServerError},
			wantStatus: http.StatusInternalServerError,
			wantError:  recorder.ErrorTypeServerError,
			// An empty body falls back to the status text.
			wantMessage: http.StatusText(http.StatusInternalServerError),
			wantHint:    utils.MaskSecret(userSecretKey),
		},
		{
			name:        "UpstreamOverloaded",
			statuses:    []int{http.StatusServiceUnavailable},
			body:        `{"error":{"message":"engine overloaded"}}`,
			wantStatus:  http.StatusServiceUnavailable,
			wantError:   recorder.ErrorTypeOverloaded,
			wantMessage: "engine overloaded",
			wantHint:    utils.MaskSecret(userSecretKey),
		},
		{
			name:       "PooledKey",
			pooled:     true,
			statuses:   []int{http.StatusUnauthorized, http.StatusOK},
			wantStatus: http.StatusOK,
			wantHint:   utils.MaskSecret("second-key"),
		},
		{
			name:       "StartFails",
			failStart:  true,
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:           "TransportError",
			transportError: true,
			wantStatus:     http.StatusBadGateway,
			wantError:      recorder.ErrorTypeUnknown,
			wantMessage:    io.ErrClosedPipe.Error(),
			wantHint:       utils.MaskSecret(userSecretKey),
		},
		{
			name:        "ReadError",
			readError:   true,
			statuses:    []int{http.StatusOK},
			wantStatus:  http.StatusOK,
			wantError:   recorder.ErrorTypeUnknown,
			wantMessage: io.ErrUnexpectedEOF.Error(),
			wantHint:    utils.MaskSecret(userSecretKey),
		},
		{
			name:       "Abort",
			readError:  true,
			abort:      true,
			statuses:   []int{http.StatusOK},
			wantStatus: http.StatusOK,
			wantError:  recorder.ErrorTypeUnknown,
			// The aborted copy records the upstream read error, not errForwardingAborted.
			wantMessage: io.ErrUnexpectedEOF.Error(),
			wantHint:    utils.MaskSecret(userSecretKey),
		},
		{
			name:       "ClientCanceled",
			abort:      true,
			cancel:     true,
			statuses:   []int{http.StatusOK},
			body:       "chunk",
			wantStatus: http.StatusOK,
			wantError:  recorder.ErrorTypeUnknown,
			// The cancellation cause replaces errForwardingAborted.
			wantMessage: errClientGone.Error(),
			wantHint:    utils.MaskSecret(userSecretKey),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.readError {
					w.Header().Set("Content-Length", "100")
				}
				w.WriteHeader(tc.statuses[calls.Add(1)-1])
				if tc.readError {
					_, _ = io.WriteString(w, "chunk")
				}
				_, _ = io.WriteString(w, tc.body)
				if tc.cancel {
					// Keep the stream open until the client cancellation reaches upstream.
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				}
			}))
			t.Cleanup(upstream.Close)

			cfg := config.OpenAI{BaseURL: upstream.URL}
			if tc.pooled {
				cfg.KeyPool = newTestPool(t, "first-key", "second-key")
			}
			rec := &testutil.MockRecorder{}
			var r recorder.Recorder = rec
			if tc.failStart {
				r = &failingStartRecorder{}
			}
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
			gate := aibridge.NewInflightGate(logger)
			t.Cleanup(gate.Close)

			h, err := newForwardingHandler(provider.NewOpenAI(cfg), logger, nil, noop.NewTracerProvider().Tracer(t.Name()), gate, r)
			require.NoError(t, err)
			if tc.transportError {
				h.transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, io.ErrClosedPipe })
			}
			req := requestWithAuth(t, strings.NewReader("{}"))
			req.Header.Set("User-Agent", userAgent)
			req.Header.Set("session-id", "session-1")
			req.Header.Set("X-Coder-Agent-Firewall-Session-Id", firewallID)
			req.Header.Set("X-Coder-Agent-Firewall-Sequence-Number", "42")
			if tc.pooled {
				req.Header.Del("Authorization")
			}

			response := httptest.NewRecorder()
			var w http.ResponseWriter = response
			if tc.cancel {
				ctx, cancel := context.WithCancelCause(req.Context())
				t.Cleanup(func() { cancel(nil) })
				req = req.WithContext(ctx)
				w = cancelOnWrite{ResponseRecorder: response, cancel: cancel}
			}
			before := time.Now()
			if tc.abort {
				// Set ServerContextKey so ReverseProxy panics with ErrAbortHandler
				// when copying the upstream body fails.
				req = req.WithContext(context.WithValue(req.Context(), http.ServerContextKey, &http.Server{ReadHeaderTimeout: codertestutil.WaitShort}))
				require.PanicsWithValue(t, http.ErrAbortHandler, func() { h.ServeHTTP(w, req) })
			} else {
				h.ServeHTTP(w, req)
			}
			require.NoError(t, gate.Shutdown(codertestutil.Context(t, codertestutil.WaitLong)))
			require.Equal(t, tc.wantStatus, response.Code)
			require.EqualValues(t, len(tc.statuses), calls.Load())
			if tc.failStart {
				return
			}
			starts := rec.RecordedInterceptions()
			require.Len(t, starts, 1)
			start := starts[0]
			id, err := uuid.Parse(start.ID)
			require.NoError(t, err)
			require.NotEqual(t, uuid.Nil, id)
			require.WithinRange(t, start.StartedAt, before, time.Now())
			wantKind := credential.KindBYOK
			wantStartHint := utils.MaskSecret(userSecretKey)
			if tc.pooled {
				wantKind = credential.KindCentralized
				wantStartHint = credential.HintFailoverKey
			}
			require.Equal(t, &recorder.InterceptionRecord{
				ID:                          start.ID,
				InitiatorID:                 aibcontext.ActorIDFromContext(req.Context()),
				Metadata:                    recorder.Metadata{"Username": t.Name()},
				Provider:                    config.ProviderOpenAI,
				ProviderName:                "openai",
				StartedAt:                   start.StartedAt,
				ClientSessionID:             new("session-1"),
				Client:                      string(client.Codex),
				UserAgent:                   userAgent,
				AgentFirewallSessionID:      new(firewallID),
				AgentFirewallSequenceNumber: new(int32(42)),
				CredentialKind:              wantKind,
				CredentialHint:              wantStartHint,
			}, start)

			end := rec.RecordedInterceptionEnd(start.ID)
			require.NotNil(t, end)
			require.WithinRange(t, end.EndedAt, start.StartedAt, time.Now())
			require.Equal(t, &recorder.InterceptionRecordEnded{
				ID:             start.ID,
				EndedAt:        end.EndedAt,
				CredentialHint: tc.wantHint,
				ErrorType:      tc.wantError,
				ErrorMessage:   tc.wantMessage,
			}, end)
		})
	}
}
