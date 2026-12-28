//go:build !slim

package cli

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"go.opentelemetry.io/otel/trace"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/coderd/aibridged"
	"github.com/coder/coder/v2/coderd/aibridged/proto"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
)

const providerTestTimeout = 10 * time.Second

// providerTester sends each test through the provider's passthrough handler,
// the handler real traffic on that route uses, without adding the provider to
// the gateway's live providers.
type providerTester struct {
	cfg    codersdk.AIBridgeConfig
	logger slog.Logger
	tracer trace.Tracer
}

// NewProviderTester returns the [aibridged.ProviderTester] shared by embedded
// and standalone gateways.
func NewProviderTester(cfg codersdk.AIBridgeConfig, logger slog.Logger, tracer trace.Tracer) aibridged.ProviderTester {
	return &providerTester{cfg: cfg, logger: logger, tracer: tracer}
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
	// Without a key the probe could only fail. Claude Platform for AWS signs
	// requests with AWS credentials instead.
	if len(spec.Keys) == 0 && claudePlatformConfig(spec.BaseURL, spec.ClaudePlatformAWS) == nil {
		return providerTestFailed("Add an API key to test this provider.")
	}
	prov, err := buildProvider(ctx, spec, t.cfg, t.logger, nil)
	if err != nil {
		return providerTestFailed("The provider configuration is invalid: %s.", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return providerTestFailed("AI Gateway could not run the test.")
	}
	if prov.Type() == aibridge.ProviderAnthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	rw := &statusRecorder{header: http.Header{}}
	aibridge.NewPassthroughHandler(prov, t.logger, nil, t.tracer).ServeHTTP(rw, req)

	switch status := rw.status; {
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
