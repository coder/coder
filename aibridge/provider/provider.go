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
	"github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/utils"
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

// Route is a provider route, relative to the provider's RoutePrefix().
type Route struct {
	// Method limits the route to one HTTP method. Empty accepts any method.
	// As in [http.ServeMux], GET also accepts HEAD.
	Method string
	// Path is an [http.ServeMux]-compatible path.
	// See https://pkg.go.dev/net/http#hdr-Patterns-ServeMux.
	Path string
	// RequiresTranslation marks a bridged route that needs protocol conversion
	// instead of direct forwarding in proxy mode.
	RequiresTranslation bool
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

	// ResolveUpstreamAuth selects authentication for a bridged proxy request
	// before its body is read. Coder credentials must already be removed.
	ResolveUpstreamAuth(r *http.Request, logger slog.Logger) (*UpstreamAuth, error)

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

	// ActorHeaderNames maps actor attributes to the upstream headers that carry
	// them. nil means the provider sends no actor identity upstream.
	ActorHeaderNames() map[string]string
}

// UpstreamAuth binds a single proxy request's recording metadata to the
// transport that authenticates its upstream attempts.
type UpstreamAuth struct {
	kind credential.Kind
	hint string
	err  error

	// Provider-specific changes run on each attempt, after key injection.
	wrap func(inner http.RoundTripper, model string) http.RoundTripper
	key  *credential.BYOK
	pool *keypool.KeyFailoverConfig
}

// Kind identifies the credential selected at preflight.
func (a *UpstreamAuth) Kind() credential.Kind { return a.kind }

// Hint identifies the selected credential, updated on each pooled key attempt.
func (a *UpstreamAuth) Hint() string { return a.hint }

// Err reports a pool failure rendered as an HTTP response rather than a
// transport error.
func (a *UpstreamAuth) Err() error { return a.err }

// NewBYOKAuth restores the selected client key after proxy header sanitization.
func NewBYOKAuth(key credential.BYOK) *UpstreamAuth {
	return &UpstreamAuth{kind: key.Kind(), hint: key.Hint(), key: &key}
}

// keyAuth handles user and pooled keys. For IAM it records only metadata;
// the provider supplies the signing transport.
func keyAuth(cred credential.Credential, cfg keypool.KeyFailoverConfig) *UpstreamAuth {
	if byok, ok := credential.AsBYOK(cred); ok {
		return NewBYOKAuth(byok)
	}
	auth := &UpstreamAuth{kind: cred.Kind(), hint: cred.Hint()}
	if _, ok := credential.AsCentralizedPool(cred); ok {
		auth.pool = &cfg
	}
	return auth
}

// WrapTransport applies the selected authentication to the final upstream
// request. The model is available only after reading the request body.
func (a *UpstreamAuth) WrapTransport(inner http.RoundTripper, model string) http.RoundTripper {
	if a.wrap != nil {
		inner = a.wrap(inner, model)
	}
	if key := a.key; key != nil {
		value := key.Secret
		if key.Header == headers.AuthHeaderAuthorization {
			value = "Bearer " + value
		}
		return upstreamTransport(func(req *http.Request) (*http.Response, error) {
			req = req.Clone(req.Context())
			req.Header.Set(key.Header, value)
			return inner.RoundTrip(req)
		})
	}
	if a.pool == nil {
		return inner
	}

	// TODO: Have key failover report the key hint and pool error directly.
	// https://linear.app/codercom/issue/AIGOV-795
	failover := *a.pool
	failover.IsBYOK = nil // Preflight already selected the pool.
	failover.InjectAuthKey = func(header *http.Header, key string) {
		a.hint = utils.MaskSecret(key)
		a.pool.InjectAuthKey(header, key)
	}
	failover.BuildKeyPoolResponse = func(keyErr *keypool.Error) *http.Response {
		a.err = keyErr
		return a.pool.BuildKeyPoolResponse(keyErr)
	}
	return keypool.NewKeyFailoverTransport(inner, failover)
}

type upstreamTransport func(*http.Request) (*http.Response, error)

func (f upstreamTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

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
