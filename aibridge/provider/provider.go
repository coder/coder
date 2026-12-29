package provider

import (
	"net/http"
	"net/url"
	"regexp"

	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/extractors"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/recorder"
)

// ErrUnknownRoute is returned when a request path does not match any of the
// provider's routes.
var ErrUnknownRoute = xerrors.New("unknown route")

// PassthroughTransportWrapper is an optional capability implemented by
// providers that authenticate by signing requests or by minting tokens rather
// than by injecting a static key. Passthrough auth is otherwise driven entirely
// by the key pool, so without this the provider's passthrough routes would be
// unauthenticated.
//
// The returned transport wraps inner and is installed beneath the key failover
// transport, so BYOK and centralized keys still take precedence.
type PassthroughTransportWrapper interface {
	WrapPassthroughTransport(inner http.RoundTripper) http.RoundTripper
}

// ProxyForwarder lets a provider determine proxy mode support based on
// its upstream protocol rather than the credential type.
type ProxyForwarder interface {
	// CheckProxyForwarding returns an error if proxy mode is unsupported.
	CheckProxyForwarding() error
}

// Route is a provider route, relative to the provider's RoutePrefix().
type Route struct {
	// Method limits the route to one HTTP method. Empty accepts any method.
	// As in [http.ServeMux], GET also accepts HEAD.
	Method string
	// Path is an [http.ServeMux]-compatible path.
	// See https://pkg.go.dev/net/http#hdr-Patterns-ServeMux.
	Path string
}

// MountPattern returns the [http.ServeMux] pattern that mounts the route under
// prefix.
func (r Route) MountPattern(prefix string) (string, error) {
	pattern, err := url.JoinPath(prefix, r.Path)
	if err != nil {
		return "", err
	}
	if r.Method != "" {
		pattern = r.Method + " " + pattern
	}
	return pattern, nil
}

// ErrNoCredential is returned when a request has no usable BYOK credential
// and the provider has no configured alternative for upstream authentication.
var ErrNoCredential = xerrors.New("no credential: request is not BYOK and the provider has no centralized keys")

// Provider defines routes (bridged and passed through) for given provider.
// Bridged routes are processed by dedicated interceptors.
//
// All routes have following pattern:
//   - https://coder.host.com/api/v2 + /ai-gateway      + /{provider.RoutePrefix()}  + /{bridged or passthrough route}
//     {host}                          {ai-gateway root}   {provider prefix}            {provider route}
//
// {host} + {ai-gateway root} + {provider prefix} form the base URL used in tools/clients using AI Gateway (e.g. Claude/Codex).
//
// When request is bridged, interceptor created based on route processes the request.
// When request is passed through the {host} + {ai-gateway root} + {provider prefix} URL part
// is replaced by provider's base URL and request is forwarded.
// This mirrors behavior in bridged routes and SDKs used by interceptors.
//
// Example:
//
//   - OpenAI chat completions
//     AI Gateway base URL (set in Codex): "https://host.coder.com/api/v2/ai-gateway/openai/v1"
//     Upstream base URl (set in coder config): http://api.openai.com/v1
//     Request: Codex -> https://host.coder.com/api/v2/ai-gateway/openai/v1/chat/completions -> AI Gateway -> http://api.openai.com/v1/chat/completions
//     url change: 'https://host.coder.com/api/v2/ai-gateway/openai/v1' -> 'http://api.openai.com/v1' | '/chat/completions' suffix remains the same
//
//   - Anthropic messages
//     AI Gateway base URL (set in Codex): "https://host.coder.com/api/v2/ai-gateway/anthropic"
//     Upstream base URl (set in coder config): http://api.anthropic.com
//     Request: Codex -> https://host.coder.com/api/v2/ai-gateway/anthropic/v1/messages -> AI Gateway -> http://api.anthropic.com/v1/messages
//     url change: 'https://host.coder.com/api/v2/ai-gateway/anthropic' -> 'http://api.anthropic.com' | '/v1/messages' suffix remains the same
//
// !Note!
// OpenAI and Anthropic use different route patterns.
// OpenAI includes the version '/v1' in the base url while Anthropic does not.
// More details/examples: https://github.com/coder/aibridge/pull/174#discussion_r2782320152
type Provider interface {
	// Type returns the provider type: "copilot", "openai", or "anthropic".
	// Multiple provider instances can share the same type.
	Type() string
	// Name returns the provider instance name.
	// Defaults to Type() when not explicitly configured.
	Name() string
	// Enabled reports whether the provider should serve requests.
	Enabled() bool
	// BaseURL defines the base URL endpoint for this provider's API.
	BaseURL() string

	// CreateInterceptor starts a new [Interceptor] which is responsible for intercepting requests,
	// communicating with the upstream provider and formulating a response to be sent to the requesting client.
	CreateInterceptor(http.ResponseWriter, *http.Request, trace.Tracer) (intercept.Interceptor, error)

	// CreateExtractor returns a request-scoped [extractors.Extractor] for a
	// proxied request. path is the full request path, including RoutePrefix().
	// logger is the request logger, carrying the request's fields.
	// nil means extraction is not implemented for the path, not that forwarding
	// is rejected.
	CreateExtractor(path string, logger slog.Logger) extractors.Extractor

	// ResolveCredential determines the upstream credential for a request.
	// Coder authentication credentials must already have been removed from it.
	// Remaining provider authentication headers are interpreted as BYOK credentials.
	ResolveCredential(*http.Request) (credential.Credential, error)

	// RoutePrefix returns a prefix on which the provider's bridged and passthroguh routes will be registered.
	// Must be unique across providers to avoid conflicts.
	RoutePrefix() string

	// BridgedRoutes returns the routes handled by interceptors or proxy extractors.
	BridgedRoutes() []Route
	// PassthroughRoutes returns the routes which are not currently intercepted and
	// must be handled by the upstream directly. Providers using centralized
	// credentials should restrict these routes to known-safe operations.
	PassthroughRoutes() []Route

	// AuthHeader returns the name of the header which the provider expects to find its authentication
	// token in.
	AuthHeader() string
	// KeyFailoverConfig returns the per-provider configuration for
	// automatic key failover on passthrough routes.
	KeyFailoverConfig(logger slog.Logger) keypool.KeyFailoverConfig

	// KeyPool returns the provider's key pool for centralized keys, or nil
	// when the provider is BYOK only.
	KeyPool() *keypool.Pool

	// CircuitBreakerConfig returns the circuit breaker configuration for the provider.
	CircuitBreakerConfig() *config.CircuitBreaker

	// CategorizeError maps a terminal upstream error produced by this provider
	// (its SDK errors and response envelopes) to a recorder.ErrorType. It
	// returns nil when the error is not recognized as one of this provider's,
	// so the caller can fall back to provider-agnostic handling.
	CategorizeError(err error) *recorder.ErrorType

	// APIDumpDir returns the directory path for dumping API requests and responses.
	// Empty string is returned when API dumping is not enabled.
	APIDumpDir() string
}

// validProviderName matches lowercase alphanumeric names separated by hyphens.
var validProviderName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidateProviders checks that provider names are valid and unique.
func ValidateProviders(providers []Provider) error {
	names := make(map[string]bool, len(providers))
	for _, prov := range providers {
		name := prov.Name()
		if !validProviderName.MatchString(name) {
			return xerrors.Errorf("invalid provider name %q: must contain only lowercase alphanumeric characters and hyphens", name)
		}
		if names[name] {
			return xerrors.Errorf("duplicate provider name: %q", name)
		}
		names[name] = true
	}
	return nil
}

// CollectKeyPools returns the non-nil key pools of the given providers.
func CollectKeyPools(providers []Provider) []*keypool.Pool {
	pools := make([]*keypool.Pool, 0, len(providers))
	for _, prov := range providers {
		if pool := prov.KeyPool(); pool != nil {
			pools = append(pools, pool)
		}
	}
	return pools
}
