package integrationtest

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogjson"
	"github.com/coder/coder/v2/aibridge"
	"github.com/coder/coder/v2/aibridge/aibridgetest"
	"github.com/coder/coder/v2/aibridge/config"
	aibcontext "github.com/coder/coder/v2/aibridge/context"
	"github.com/coder/coder/v2/aibridge/fixtures"
	"github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/aibridge/mcp"
	"github.com/coder/coder/v2/aibridge/metrics"
	"github.com/coder/coder/v2/aibridge/provider"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/x/proxy"
)

const (
	pathAnthropicMessages      = "/anthropic/v1/messages"
	pathOpenAIChatCompletions  = "/openai/v1/chat/completions"
	pathOpenAIResponses        = "/openai/v1/responses"
	pathCopilotChatCompletions = "/copilot/chat/completions"
	pathCopilotResponses       = "/copilot/responses"

	// providerBedrock identifies a Bedrock provider in [withProvider].
	// other providers use config.Provider* constants.
	providerBedrock = "bedrock"

	// defaults
	apiKey          = "api-key"
	defaultActorID  = "ae235cc1-9f8f-417d-a636-a7b170bac62e"
	defaultAPIKeyID = "integration-test-api-key-id"
)

var (
	defaultTracer = otel.Tracer("integrationtest")
	// defaultActorUUID is defaultActorID parsed for the request actor; records
	// and labels compare against the string form.
	defaultActorUUID = uuid.MustParse(defaultActorID)
)

type bridgeConfig struct {
	// proxyMode serves [proxy.NewRouter], which executes requests through
	// ReverseProxy.
	// Default remains interception mode that uses [aibridge.NewRequestBridge],
	// which executes requests through interceptors.
	proxyMode        bool
	providerBuilders []func(t *testing.T, upstreamURL string) aibridge.Provider
	metrics          *metrics.Metrics
	tracer           trace.Tracer
	mcpProxy         mcp.ServerProxier
	// noMCPProxy leaves the proxier nil instead of falling back to
	// NoopMCPManager, which is non-nil and reports zero tools.
	noMCPProxy    bool
	actorID       uuid.UUID
	actorUsername string
	logger        slog.Logger
	// apiKeyID is stamped on the request actor. Recorders require it, so
	// [newBridgeTestServer] defaults it to defaultAPIKeyID.
	apiKeyID string
	// structuredLogging makes the bridge emit AI Gateway interception
	// records in the format described by [recorder.InterceptionLogMarker].
	structuredLogging bool
	// recorderMiddleware is inserted below the logging middleware, as the
	// bridge pool does for deployment record policy.
	recorderMiddleware []recorder.Middleware
	// logSink, if set, also receives every log line as JSON.
	logSink io.Writer
}

// bridgeTestServer wraps an httptest.Server running a RequestBridge or, in
// proxy mode, a proxy Router.
type bridgeTestServer struct {
	*httptest.Server
	Recorder *testutil.MockRecorder
	// Bridge is nil in proxy mode.
	Bridge *aibridge.RequestBridge
	// gate admits every request the server handles.
	gate *aibridge.InflightGate
}

// awaitRecordings stops admission and waits until every admitted request has
// finished recording. Call it after the case's final request and before
// asserting records: proxy mode records after the response completes, so
// reading the response to EOF does not order the records.
func (s *bridgeTestServer) awaitRecordings(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitLong)
	defer cancel()
	require.NoError(t, s.gate.Shutdown(ctx), "recording did not finish")
}

// makeRequest builds and executes an HTTP request against this server.
// Optional headers are applied after the default Content-Type.
func (s *bridgeTestServer) makeRequest(t *testing.T, method string, path string, body []byte, header ...http.Header) (*http.Response, error) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, s.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for _, h := range header {
		for k, vals := range h {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
	}
	return s.Client().Do(req)
}

type bridgeOption func(*bridgeConfig)

// withProvider adds a default-configured provider of the given type.
// When any provider option is used, the default "all providers" set is not created.
func withProvider(providerType string) bridgeOption {
	return func(c *bridgeConfig) {
		c.providerBuilders = append(c.providerBuilders, func(t *testing.T, addr string) aibridge.Provider {
			return newDefaultProvider(t, providerType, addr)
		})
	}
}

// withCustomProvider adds a pre-built provider. The upstream URL passed to
// [newBridgeTestServer] is ignored for this provider.
// When any provider option is used, the default "all providers" set is not created.
func withCustomProvider(p aibridge.Provider) bridgeOption {
	return func(c *bridgeConfig) {
		c.providerBuilders = append(c.providerBuilders, func(*testing.T, string) aibridge.Provider {
			return p
		})
	}
}

// withProxyMode serves [proxy.NewRouter] when enabled, and the default
// [aibridge.NewRequestBridge] otherwise.
func withProxyMode(enabled bool) bridgeOption {
	return func(c *bridgeConfig) { c.proxyMode = enabled }
}

// withMetrics sets the Prometheus metrics for the bridge.
func withMetrics(m *metrics.Metrics) bridgeOption {
	return func(c *bridgeConfig) { c.metrics = m }
}

// withTracer overrides the default tracer.
func withTracer(t trace.Tracer) bridgeOption {
	return func(c *bridgeConfig) { c.tracer = t }
}

// withMCP sets the MCP server proxier (default: NoopMCPManager).
func withMCP(p mcp.ServerProxier) bridgeOption {
	return func(c *bridgeConfig) { c.mcpProxy = p }
}

// withLogSink copies every log line the bridge writes to w as JSON, in
// addition to the test log.
func withLogSink(w io.Writer) bridgeOption {
	return func(c *bridgeConfig) { c.logSink = w }
}

// withActor sets the actor ID and username for the BaseContext.
func withActor(id uuid.UUID, username string) bridgeOption {
	return func(c *bridgeConfig) { c.actorID = id; c.actorUsername = username }
}

// newBridgeTestServer creates a fully configured test server running
// a RequestBridge with sensible defaults:
//   - interception mode (unless withProxyMode(true))
//   - All standard providers (unless withProvider / withCustomProvider)
//   - NoopMCPManager (unless withMCP)
//   - slogtest debug logger
//   - defaultTracer (unless withTracer)
//   - defaultActorID with no username (unless withActor)
//   - defaultAPIKeyID (unless apiKeyID is set)
func newBridgeTestServer(
	ctx context.Context,
	t *testing.T,
	upstreamURL string,
	opts ...bridgeOption,
) *bridgeTestServer {
	t.Helper()

	cfg := &bridgeConfig{
		actorID: defaultActorUUID,
	}
	for _, o := range opts {
		o(cfg)
	}
	if cfg.apiKeyID == "" {
		cfg.apiKeyID = defaultAPIKeyID
	}
	if cfg.tracer == nil {
		cfg.tracer = defaultTracer
	}
	cfg.logger = newLogger(t)
	if cfg.logSink != nil {
		cfg.logger = cfg.logger.AppendSinks(slogjson.Sink(cfg.logSink))
	}
	if cfg.mcpProxy == nil && !cfg.noMCPProxy {
		cfg.mcpProxy = newNoopMCPManager()
	}

	// Resolve providers: use explicit builders when provided, otherwise
	// create default providers for every supported type.
	var providers []aibridge.Provider
	if len(cfg.providerBuilders) > 0 {
		for _, b := range cfg.providerBuilders {
			providers = append(providers, b(t, upstreamURL))
		}
	} else {
		providers = []aibridge.Provider{
			newDefaultProvider(t, config.ProviderAnthropic, upstreamURL),
			newDefaultProvider(t, config.ProviderOpenAI, upstreamURL),
		}
	}

	mockRec := &testutil.MockRecorder{}
	rec := aibridge.NewRecorder(cfg.logger, cfg.tracer, cfg.structuredLogging, mockRec, cfg.recorderMiddleware...)

	// gate admits every request, so shutting it down waits for interception
	// handlers to return and for proxy recording to finish.
	gate := aibridge.NewInflightGate(cfg.logger)
	t.Cleanup(gate.Close)
	var (
		handler http.Handler
		bridge  *aibridge.RequestBridge
	)
	if cfg.proxyMode {
		router, err := proxy.NewRouter(ctx, providers, cfg.logger, cfg.metrics, cfg.tracer, gate, rec)
		require.NoError(t, err)
		handler = router
	} else {
		var err error
		bridge, err = aibridge.NewRequestBridge(
			ctx, providers, rec, cfg.mcpProxy,
			cfg.logger, cfg.metrics, cfg.tracer,
		)
		require.NoError(t, err)
		handler = gate.Middleware(bridge)
	}

	actor := aibcontext.Actor{
		ID:       cfg.actorID,
		APIKeyID: cfg.apiKeyID,
		Username: cfg.actorUsername,
	}
	srv := httptest.NewUnstartedServer(handler)
	srv.Config.BaseContext = func(_ net.Listener) context.Context {
		return aibcontext.AsActor(ctx, actor)
	}
	srv.Start()
	t.Cleanup(srv.Close)

	return &bridgeTestServer{
		Server:   srv,
		Recorder: mockRec,
		Bridge:   bridge,
		gate:     gate,
	}
}

// setupInjectedToolTest abstracts common setup required for injected-tool integration tests.
// Extra bridge options (e.g. [withProvider]) are appended after the built-in
// MCP / tracer / actor options. When no provider option is given the default
// provider set (all providers) is used.
func setupInjectedToolTest(
	t *testing.T,
	fixture []byte,
	streaming bool,
	tracer trace.Tracer,
	path string,
	toolRequestValidatorFn func(*http.Request, []byte),
	opts ...bridgeOption,
) (*bridgeTestServer, *mockMCP, *http.Response) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitLong)
	t.Cleanup(cancel)

	fix := fixtures.Parse(t, fixture)

	// Setup mock server for multi-turn interaction.
	// First request → tool call response
	// Second request → final response.
	firstResp := testutil.NewFixtureResponse(fix)
	toolResp := testutil.NewFixtureToolResponse(fix)
	toolResp.OnRequest = toolRequestValidatorFn
	upstream := testutil.NewMockUpstream(ctx, t, firstResp, toolResp)

	mockMCP := setupMCPForTest(t, tracer)

	allOpts := []bridgeOption{
		withMCP(mockMCP),
		withTracer(tracer),
		withActor(defaultActorUUID, ""),
	}
	allOpts = append(allOpts, opts...)
	bridgeServer := newBridgeTestServer(ctx, t, upstream.URL, allOpts...)

	// Add the stream param to the request.
	reqBody, err := sjson.SetBytes(fix.Request(), "stream", streaming)
	require.NoError(t, err)

	resp, err := bridgeServer.makeRequest(t, http.MethodPost, path, reqBody)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// Drain the body so the bridge handler returns and asyncRecorder.Wait()
	// flushes pending recordings (see aibridge/bridge.go:newInterceptionProcessor).
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))

	return bridgeServer, mockMCP, resp
}

// newDefaultProvider creates a Provider with default test configuration.
func newDefaultProvider(t *testing.T, providerType string, addr string) aibridge.Provider {
	client := testutil.NewHTTPClient(t)
	switch providerType {
	case config.ProviderAnthropic:
		return aibridgetest.NewAnthropicProvider(t, anthropicCfg(addr, client, apiKey), nil)
	case config.ProviderOpenAI:
		return provider.NewOpenAI(openAICfg(addr, client, apiKey))
	case providerBedrock:
		return aibridgetest.NewAnthropicProvider(t, anthropicCfg(addr, client, apiKey), bedrockCfg(addr))
	default:
		panic("unknown provider type: " + providerType)
	}
}
