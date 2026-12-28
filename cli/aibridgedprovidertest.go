//go:build !slim

package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"
	"storj.io/drpc"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/coderd/aibridged"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
)

const providerTestTimeout = 10 * time.Second

// providerTester runs each test on a temporary [aibridged.Server] whose only
// provider is the one under test. The probe takes the same path as real
// traffic without touching the gateway's live providers or metrics.
type providerTester struct {
	client      aibridged.ClientFunc
	cfg         codersdk.AIBridgeConfig
	experiments codersdk.Experiments
	logger      slog.Logger
	tracer      trace.Tracer
}

// NewProviderTester returns the [aibridged.ProviderTester] shared by embedded
// and standalone gateways. client is the gateway's live coderd client.
func NewProviderTester(client aibridged.ClientFunc, cfg codersdk.AIBridgeConfig, experiments codersdk.Experiments, logger slog.Logger, tracer trace.Tracer) aibridged.ProviderTester {
	return &providerTester{
		client:      client,
		cfg:         cfg,
		experiments: experiments,
		logger:      logger,
		tracer:      tracer,
	}
}

// Test sends one list-models request to the provider's upstream.
//
// SECURITY: pp carries plaintext API keys. Do not log it.
func (t *providerTester) Test(ctx context.Context, pp *proto.AIProvider) *proto.AIProviderTestResult {
	ctx, cancel := context.WithTimeout(ctx, providerTestTimeout)
	defer cancel()

	spec := protoToProviderSpec(pp)
	// The form may hold a provider that is disabled or not saved yet.
	spec.Enabled = true
	path, ok := providerTestPath(spec.Type)
	if !ok {
		return providerTestFailed("Testing %s providers is not supported.", spec.Type)
	}
	prov, err := buildProvider(ctx, spec, t.cfg, t.logger, nil)
	if err != nil {
		return providerTestFailed("The provider configuration is invalid: %s.", err)
	}

	status, err := t.probe(ctx, prov, path)
	if err != nil {
		t.logger.Warn(ctx, "ai provider test did not run", slog.F("provider", spec.Name), slog.Error(err))
		return providerTestFailed("AI Gateway could not run the test.")
	}
	switch {
	case status >= http.StatusOK && status < http.StatusMultipleChoices:
		return &proto.AIProviderTestResult{Ok: true}
	// The key pool answers 502 once the upstream has rejected every key.
	case status == http.StatusUnauthorized, status == http.StatusForbidden,
		status == http.StatusBadGateway && keysRejected(prov.KeyPool()):
		return providerTestFailed("The provider rejected the API key.")
	case status == http.StatusBadGateway:
		return providerTestFailed("AI Gateway could not reach the provider at %s.", prov.BaseURL())
	default:
		return providerTestFailed("The provider answered with HTTP %d.", status)
	}
}

// probe serves one request through a temporary gateway and returns the
// response status.
func (t *providerTester) probe(ctx context.Context, prov aibridge.Provider, path string) (int, error) {
	// No provider watch is attached, so the temporary gateway neither loads
	// the saved providers nor runs tests of its own.
	srv, err := aibridged.New(ctx, func(ctx context.Context) (aibridged.DRPCClient, error) {
		client, err := t.client(ctx)
		if err != nil {
			return nil, err
		}
		return sharedClient{client}, nil
	}, t.logger.Leveled(slog.LevelWarn), t.tracer, t.experiments, nil)
	if err != nil {
		return 0, xerrors.Errorf("start temporary gateway: %w", err)
	}
	defer srv.Close()

	// Client returns once the gateway has selected its mode.
	if _, err := srv.Client(ctx); err != nil {
		return 0, xerrors.Errorf("connect temporary gateway: %w", err)
	}
	if err := srv.ReplaceProviders(ctx, []aibridge.Provider{prov}); err != nil {
		return 0, xerrors.Errorf("load provider: %w", err)
	}
	handler, err := srv.GetRequestHandler(ctx, aibridged.Request{})
	if err != nil {
		return 0, xerrors.Errorf("get request handler: %w", err)
	}

	target, err := url.JoinPath(prov.RoutePrefix(), path)
	if err != nil {
		return 0, xerrors.Errorf("build request path: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, xerrors.Errorf("build request: %w", err)
	}
	if prov.Type() == aibridge.ProviderAnthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	rw := &statusRecorder{header: http.Header{}}
	handler.ServeHTTP(rw, req)
	return rw.status, nil
}

// providerTestPath returns the authenticated, non-generative passthrough route
// probed for a provider type, relative to the provider's route prefix. Bedrock
// and Copilot have none.
func providerTestPath(providerType database.AIProviderType) (string, bool) {
	switch providerType {
	case database.AIProviderTypeAnthropic:
		return "/v1/models", true
	case database.AIProviderTypeOpenrouter:
		// OpenRouter lists models without authentication.
		return "/models/user", true
	case database.AIProviderTypeOpenai,
		database.AIProviderTypeAzure,
		database.AIProviderTypeGoogle,
		database.AIProviderTypeOpenaiCompat,
		database.AIProviderTypeVercel:
		return "/models", true
	default:
		return "", false
	}
}

func providerTestFailed(format string, args ...any) *proto.AIProviderTestResult {
	return &proto.AIProviderTestResult{Message: fmt.Sprintf(format, args...)}
}

// keysRejected reports whether the probe left the pool without a usable key.
func keysRejected(pool *keypool.Pool) bool {
	return pool != nil && !slices.Contains(pool.PoolState(), keypool.KeyStateValid)
}

// sharedClient hands a gateway's live coderd client to a temporary
// [aibridged.Server], which closes its client's connection on shutdown. The
// live connection must stay open.
type sharedClient struct {
	aibridged.DRPCClient
}

func (c sharedClient) DRPCConn() drpc.Conn {
	return sharedConn{c.DRPCClient.DRPCConn()}
}

type sharedConn struct {
	drpc.Conn
}

func (sharedConn) Close() error { return nil }

// statusRecorder is an [http.ResponseWriter] that keeps the status and drops
// the body.
type statusRecorder struct {
	header http.Header
	status int
}

func (w *statusRecorder) Header() http.Header { return w.header }

func (w *statusRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *statusRecorder) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return len(p), nil
}
