// Package mockprovider provides a configurable [provider.Provider] for tests.
// It is a subpackage so the mock can depend on packages whose tests import
// testutil without creating an import cycle.
package mockprovider

import (
	"fmt"
	"net/http"

	"go.opentelemetry.io/otel/trace"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/extractors"
	aibheaders "github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/provider"
	"github.com/coder/coder/v2/aibridge/recorder"
)

type MockProvider struct {
	NameStr         string
	URL             string
	Disabled        bool
	Bridged         []string
	Passthrough     []string
	InterceptorFunc func(w http.ResponseWriter, r *http.Request, tracer trace.Tracer) (intercept.Interceptor, error)
}

func (m *MockProvider) Type() string        { return m.NameStr }
func (m *MockProvider) Name() string        { return m.NameStr }
func (m *MockProvider) Enabled() bool       { return !m.Disabled }
func (m *MockProvider) BaseURL() string     { return m.URL }
func (m *MockProvider) RoutePrefix() string { return fmt.Sprintf("/%s", m.NameStr) }
func (*MockProvider) AuthHeader() string    { return "Authorization" }

func (m *MockProvider) BridgedRoutes() []provider.Route     { return routesForPaths(m.Bridged) }
func (m *MockProvider) PassthroughRoutes() []provider.Route { return routesForPaths(m.Passthrough) }

func routesForPaths(paths []string) []provider.Route {
	routes := make([]provider.Route, 0, len(paths))
	for _, path := range paths {
		routes = append(routes, provider.Route{Path: path})
	}
	return routes
}

// ResolveUpstreamAuth returns a fixed BYOK credential for tests.
func (*MockProvider) ResolveUpstreamAuth(*http.Request, slog.Logger) (*provider.UpstreamAuth, error) {
	return provider.NewBYOKAuth(credential.BYOK{Secret: "test-key", Header: aibheaders.AuthHeaderAuthorization}), nil
}

func (*MockProvider) KeyPool() *keypool.Pool { return nil }
func (*MockProvider) KeyFailoverConfig(_ slog.Logger) keypool.KeyFailoverConfig {
	return keypool.KeyFailoverConfig{}
}
func (*MockProvider) CircuitBreakerConfig() *config.CircuitBreaker { return nil }
func (*MockProvider) APIDumpDir() string                           { return "" }
func (*MockProvider) ActorHeaderNames() map[string]string          { return nil }
func (*MockProvider) CategorizeError(error) *recorder.ErrorType    { return nil }

func (m *MockProvider) CreateInterceptor(w http.ResponseWriter, r *http.Request, tracer trace.Tracer) (intercept.Interceptor, error) {
	if m.InterceptorFunc != nil {
		return m.InterceptorFunc(w, r, tracer)
	}
	return nil, nil //nolint:nilnil // mock: no interceptor configured is not an error
}

// CreateExtractor returns nil, so proxied requests forward without extraction.
func (*MockProvider) CreateExtractor(string, slog.Logger) extractors.Extractor { return nil }
