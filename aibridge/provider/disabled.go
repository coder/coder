package provider

import (
	"fmt"
	"net/http"

	"go.opentelemetry.io/otel/trace"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/extractors"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/recorder"
)

// DisabledStub is a Provider placeholder for a configured-but-disabled
// provider. It exposes no routes, interceptors, or upstream credentials.
type DisabledStub struct {
	name         string
	providerType string
}

// NewDisabledStub returns a Provider stub that reports Enabled() == false.
// The type string is preserved so callers can distinguish provider families.
func NewDisabledStub(name, providerType string) *DisabledStub {
	return &DisabledStub{name: name, providerType: providerType}
}

func (d *DisabledStub) Type() string  { return d.providerType }
func (d *DisabledStub) Name() string  { return d.name }
func (*DisabledStub) Enabled() bool   { return false }
func (*DisabledStub) BaseURL() string { return "" }
func (d *DisabledStub) RoutePrefix() string {
	return fmt.Sprintf("/%s", d.name)
}
func (*DisabledStub) BridgedRoutes() []Route     { return nil }
func (*DisabledStub) PassthroughRoutes() []Route { return nil }
func (*DisabledStub) AuthHeader() string         { return "" }

// ResolveUpstreamAuth returns ErrNoCredential for a disabled provider.
func (*DisabledStub) ResolveUpstreamAuth(*http.Request, slog.Logger) (*UpstreamAuth, error) {
	return nil, ErrNoCredential
}

func (*DisabledStub) KeyPool() *keypool.Pool { return nil }
func (*DisabledStub) KeyFailoverConfig(_ slog.Logger) keypool.KeyFailoverConfig {
	return keypool.KeyFailoverConfig{}
}
func (*DisabledStub) CircuitBreakerConfig() *config.CircuitBreaker { return nil }
func (*DisabledStub) APIDumpDir() string                           { return "" }
func (*DisabledStub) ActorHeaderNames() map[string]string          { return nil }
func (*DisabledStub) CategorizeError(error) *recorder.ErrorType    { return nil }

func (*DisabledStub) CreateInterceptor(_ http.ResponseWriter, _ *http.Request, _ trace.Tracer) (intercept.Interceptor, error) {
	//nolint:nilnil // disabled providers never reach the interceptor.
	return nil, nil
}

// CreateExtractor returns nil. Disabled providers serve no routes.
func (*DisabledStub) CreateExtractor(string, slog.Logger) extractors.Extractor { return nil }
