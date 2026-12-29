package provider

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/circuitbreaker"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/extractors"
	aibheaders "github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/messages"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/tracing"
	"github.com/coder/coder/v2/aibridge/utils"
)

var _ Provider = &Anthropic{}

// Anthropic allows for interactions with the Anthropic API.
type Anthropic struct {
	cfg            config.Anthropic
	bedrock        *messages.BedrockRuntime
	claudePlatform *claudePlatformTransport
}

const routeMessages = "/v1/messages" // https://docs.anthropic.com/en/api/messages

var anthropicOpenErrorResponse = func() []byte {
	return []byte(`{"type":"error","error":{"type":"overloaded_error","message":"circuit breaker is open"}}`)
}

// statusOverloaded is the non-standard HTTP status Anthropic returns when its
// API is overloaded. The net/http package does not define a constant for it.
// https://platform.claude.com/docs/en/api/errors
const statusOverloaded = 529

var anthropicIsFailure = func(statusCode int) bool {
	if statusCode == statusOverloaded {
		return true
	}
	return circuitbreaker.DefaultIsFailure(statusCode)
}

func NewAnthropic(ctx context.Context, cfg config.Anthropic, bedrockCfg *config.AWSBedrock, claudePlatformCfg *config.AWSClaudePlatform) (*Anthropic, error) {
	if cfg.Name == "" {
		cfg.Name = config.ProviderAnthropic
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.anthropic.com/"
	}
	if cfg.CircuitBreaker != nil {
		cfg.CircuitBreaker.IsFailure = anthropicIsFailure
		cfg.CircuitBreaker.OpenErrorResponse = anthropicOpenErrorResponse
	}
	if bedrockCfg != nil && claudePlatformCfg != nil {
		return nil, xerrors.New("bedrock and claude platform configuration are mutually exclusive")
	}

	var bedrock *messages.BedrockRuntime
	var claudePlatform *claudePlatformTransport
	if bedrockCfg != nil {
		var err error
		bedrock, err = buildBedrockRuntime(ctx, *bedrockCfg)
		if err != nil {
			return nil, err
		}
	}

	if claudePlatformCfg != nil {
		runtimeCfg := *claudePlatformCfg
		// Unlike Bedrock, the region is never inferred from the AWS environment:
		// it selects the upstream host and the signing scope, so an implicit
		// value would silently route traffic to the wrong region.
		if err := runtimeCfg.Validate(); err != nil {
			return nil, xerrors.Errorf("claude platform config: %w", err)
		}

		// Wrap the transport without changing the caller's client or its settings.
		var client http.Client
		if cfg.HTTPClient != nil {
			client = *cfg.HTTPClient
		}
		claudePlatform = &claudePlatformTransport{
			logger: cfg.Logger,
			cfg:    runtimeCfg,
			inner:  cmp.Or(client.Transport, http.DefaultTransport),
			creds:  newLazyAWSCredentials(runtimeCfg.Region),
		}
		client.Transport = claudePlatform
		cfg.HTTPClient = &client
		cfg.BaseURL = runtimeCfg.ResolvedBaseURL()
	}

	return &Anthropic{
		cfg:            cfg,
		bedrock:        bedrock,
		claudePlatform: claudePlatform,
	}, nil
}

func (*Anthropic) Type() string {
	return config.ProviderAnthropic
}

func (p *Anthropic) Name() string {
	return p.cfg.Name
}

func (*Anthropic) Enabled() bool { return true }

func (p *Anthropic) RoutePrefix() string {
	return fmt.Sprintf("/%s", p.Name())
}

// BridgedRoutes marks Messages as requiring translation only for InvokeModel.
// Mantle serves the Messages API directly.
func (p *Anthropic) BridgedRoutes() []Route {
	invokeModel := p.bedrock != nil && p.bedrock.Cfg.ResolvedProtocol() == config.BedrockProtocolInvokeModel
	return []Route{{Path: routeMessages, RequiresTranslation: invokeModel}}
}

// PassthroughRoutes limits each route to the method its operation needs.
// These requests can carry the provider's centralized key, so other methods
// must not reach the upstream.
func (*Anthropic) PassthroughRoutes() []Route {
	return []Route{
		{Method: http.MethodGet, Path: "/v1/models"},
		{Method: http.MethodGet, Path: "/v1/models/"}, // See https://pkg.go.dev/net/http#hdr-Trailing_slash_redirection-ServeMux.
		{Method: http.MethodPost, Path: "/v1/messages/count_tokens"},
		{Method: http.MethodPost, Path: "/api/event_logging/"},
	}
}

func (p *Anthropic) CreateInterceptor(_ http.ResponseWriter, r *http.Request, tracer trace.Tracer) (_ intercept.Interceptor, outErr error) {
	id := uuid.New()
	_, span := tracer.Start(r.Context(), "Intercept.CreateInterceptor")
	defer tracing.EndSpanErr(span, &outErr)

	path := strings.TrimPrefix(r.URL.Path, p.RoutePrefix())
	if path != routeMessages {
		span.SetStatus(codes.Error, "unknown route: "+r.URL.Path)
		return nil, ErrUnknownRoute
	}

	payload, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, xerrors.Errorf("read body: %w", err)
	}

	reqPayload, err := messages.NewRequestPayload(payload)
	if err != nil {
		return nil, xerrors.Errorf("unmarshal request body: %w", err)
	}

	cfg := intercept.Config{
		ProviderName:     p.Name(),
		BaseURL:          p.BaseURL(),
		HTTPClient:       p.cfg.HTTPClient,
		APIDumpDir:       p.cfg.APIDumpDir,
		ActorHeaderNames: p.cfg.ActorHeaderNames,
	}
	cred, err := p.ResolveCredential(r)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return nil, xerrors.Errorf("resolve credential: %w", err)
	}

	var interceptor intercept.Interceptor
	if reqPayload.Stream() {
		interceptor = messages.NewStreamingInterceptor(id, reqPayload, cfg, cred, p.bedrock, r.Header, tracer)
	} else {
		interceptor = messages.NewBlockingInterceptor(id, reqPayload, cfg, cred, p.bedrock, r.Header, tracer)
	}
	span.SetAttributes(interceptor.TraceAttributes(r)...)
	return interceptor, nil
}

// CreateExtractor serves the messages route.
func (p *Anthropic) CreateExtractor(path string, logger slog.Logger) extractors.Extractor {
	if path == p.RoutePrefix()+routeMessages {
		return extractors.NewMessages(logger)
	}
	return nil
}

// ResolveCredential determines the upstream credential for a request.
// Coder authentication credentials must already have been removed from it.
// Remaining provider authentication headers are interpreted as BYOK credentials.
//
//   - X-Api-Key present: BYOK with a personal API key.
//   - Authorization present: BYOK with an access token.
//   - Neither present: centralized, using the provider's key pool with
//     failover.
//
// When both BYOK headers are present, X-Api-Key takes priority to match
// claude-code behavior. Centralized requests require a key pool, except for
// AWS-signed providers (Bedrock and Claude Platform), which
// authenticate via request signing rather than a pool.
func (p *Anthropic) ResolveCredential(r *http.Request) (credential.Credential, error) {
	if apiKey := r.Header.Get(aibheaders.AuthHeaderXAPIKey); apiKey != "" {
		return credential.BYOK{Secret: apiKey, Header: aibheaders.AuthHeaderXAPIKey}, nil
	}
	if token := aibheaders.ExtractBearerToken(r.Header.Get(aibheaders.AuthHeaderAuthorization)); token != "" {
		return credential.BYOK{Secret: token, Header: aibheaders.AuthHeaderAuthorization}, nil
	}
	if p.cfg.KeyPool != nil {
		return &credential.CentralizedPool{Pool: p.cfg.KeyPool, Header: p.AuthHeader()}, nil
	}
	if p.bedrock != nil {
		return credential.AWSSigV4{AccessKey: p.bedrock.Cfg.AccessKey}, nil
	}
	if p.claudePlatform != nil {
		return credential.AWSSigV4{}, nil
	}
	return nil, ErrNoCredential
}

// ResolveUpstreamAuth selects the request's key or Claude Platform IAM signer.
// It rejects Bedrock AWS credentials, which this provider cannot sign with in
// proxy mode.
func (p *Anthropic) ResolveUpstreamAuth(r *http.Request, logger slog.Logger) (*UpstreamAuth, error) {
	cred, err := p.ResolveCredential(r)
	if err != nil {
		return nil, err
	}
	if _, ok := cred.(credential.AWSSigV4); ok {
		if p.claudePlatform == nil {
			return nil, errors.ErrUnsupported
		}
		// An Authorization header that is not a bearer token, such as a
		// client's own SigV4 signature, cannot be forwarded. Signing instead
		// would run the request under the gateway's AWS identity.
		if r.Header.Get(aibheaders.AuthHeaderAuthorization) != "" {
			return nil, errors.ErrUnsupported
		}
	}
	auth := keyAuth(cred, p.KeyFailoverConfig(logger))
	if cp := p.claudePlatform; cp != nil {
		var sign utils.SDKMiddleware
		if _, ok := cred.(credential.AWSSigV4); ok {
			sign = cp.signer()
		}
		auth.wrap = func(inner http.RoundTripper, _ string) http.RoundTripper {
			return upstreamTransport(func(req *http.Request) (*http.Response, error) {
				return cp.roundTripWithAuth(inner, req, sign)
			})
		}
	}
	return auth, nil
}

// BaseURL returns the provider's upstream base URL. Claude Platform for AWS
// derives it from the configured region unless explicitly overridden, so its
// passthrough routes reach the same host as bridged requests.
func (p *Anthropic) BaseURL() string {
	return p.cfg.BaseURL
}

// WrapPassthroughTransport authenticates passthrough routes for providers whose
// credential is not a static header value. Passthrough auth is otherwise
// key-pool driven, which leaves an IAM-mode Claude Platform provider sending
// unsigned requests to /v1/models and friends.
//
// It is installed beneath the key failover transport, so a BYOK or centralized
// key still wins; this only fills the gap where neither is present.
func (p *Anthropic) WrapPassthroughTransport(inner http.RoundTripper) http.RoundTripper {
	cp := p.claudePlatform
	if cp == nil {
		return inner
	}
	return &claudePlatformTransport{inner: inner, cfg: cp.cfg, creds: cp.creds, logger: cp.logger, passthrough: true}
}

func (*Anthropic) AuthHeader() string {
	return aibheaders.AuthHeaderXAPIKey
}

func (p *Anthropic) KeyPool() *keypool.Pool {
	return p.cfg.KeyPool
}

func (p *Anthropic) KeyFailoverConfig(logger slog.Logger) keypool.KeyFailoverConfig {
	return keypool.KeyFailoverConfig{
		Pool:   p.cfg.KeyPool,
		Logger: logger,
		IsBYOK: func(r *http.Request) bool {
			return r.Header.Get(aibheaders.AuthHeaderXAPIKey) != "" || r.Header.Get(aibheaders.AuthHeaderAuthorization) != ""
		},
		InjectAuthKey: func(h *http.Header, key string) {
			h.Set(aibheaders.AuthHeaderXAPIKey, key)
		},
		BuildKeyPoolResponse: func(keyPoolErr *keypool.Error) *http.Response {
			return messages.ResponseErrorFromKeyPool(keyPoolErr).ToResponse()
		},
	}
}

func (p *Anthropic) CircuitBreakerConfig() *config.CircuitBreaker {
	return p.cfg.CircuitBreaker
}

func (p *Anthropic) APIDumpDir() string {
	return p.cfg.APIDumpDir
}

func (p *Anthropic) ActorHeaderNames() map[string]string {
	return p.cfg.ActorHeaderNames
}

func (*Anthropic) CategorizeError(err error) *recorder.ErrorType {
	return categorizeAnthropicError(err)
}

// Anthropic stream errors report an error type rather than an HTTP status.
var anthropicStreamErrorCategories = map[string]recorder.ErrorType{
	"invalid_request_error": recorder.ErrorTypeBadRequest,
	"not_found_error":       recorder.ErrorTypeBadRequest,
	"request_too_large":     recorder.ErrorTypeBadRequest,
	"authentication_error":  recorder.ErrorTypeUnauthorized,
	"permission_error":      recorder.ErrorTypeUnauthorized,
	"rate_limit_error":      recorder.ErrorTypeRateLimited,
	"timeout_error":         recorder.ErrorTypeTimeout,
	"api_error":             recorder.ErrorTypeServerError,
	"overloaded_error":      recorder.ErrorTypeOverloaded,
}

// categorizeAnthropicError categorizes a terminal error from an Anthropic
// (messages) provider. It returns nil when err is not an Anthropic-shaped error.
func categorizeAnthropicError(err error) *recorder.ErrorType {
	var status int
	var envErr *messages.ResponseError
	switch {
	case errors.As(err, &envErr):
		status = envErr.StatusCode
		if status == 0 && envErr.ErrorResponse != nil {
			if category, ok := anthropicStreamErrorCategories[envErr.ErrorResponse.Error.Type]; ok {
				return &category
			}
		}
	default:
		apiErr := messages.ResponseErrorFromAPIError(err)
		if apiErr == nil {
			return nil
		}
		status = apiErr.StatusCode
	}
	t := recorder.ErrorTypeFromStatus(status)
	if status == statusOverloaded {
		t = recorder.ErrorTypeOverloaded
	}
	return &t
}
