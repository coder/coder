package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/extractors"
	aibheaders "github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/awssig"
	"github.com/coder/coder/v2/aibridge/intercept/chatcompletions"
	"github.com/coder/coder/v2/aibridge/intercept/messages"
	"github.com/coder/coder/v2/aibridge/intercept/responses"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/tracing"
	"github.com/coder/coder/v2/aibridge/utils"
)

const (
	bedrockOpenAIPrefix         = "/v1"
	routeBedrockChatCompletions = bedrockOpenAIPrefix + routeChatCompletions
	routeBedrockResponses       = bedrockOpenAIPrefix + routeResponses
	routeBedrockModels          = "/v1/models"
	routeBedrockCountTokens     = routeMessages + "/count_tokens"
)

var bedrockOpenErrorResponse = func() []byte {
	return []byte(`{"type":"error","error":{"type":"api_error","message":"circuit breaker is open","code":"service_unavailable"}}`)
}

var (
	_ Provider                    = &Bedrock{}
	_ PassthroughTransportWrapper = &Bedrock{}
)

// Bedrock implements the Provider interface for AWS Bedrock. It serves the
// native Anthropic Messages route under both the invoke-model and mantle
// protocols, and the OpenAI-shaped chat-completions and responses routes under
// mantle only. A user Bedrock API key takes precedence over AWS signing.
type Bedrock struct {
	cfg      config.Anthropic
	runtime  *messages.BedrockRuntime
	basePath string // Escaped path configured on the reverse proxy.
}

// NewBedrock constructs a Bedrock provider. cfg supplies the shared
// provider-level fields (Name, BaseURL, APIDumpDir, ActorHeaderNames,
// CircuitBreaker); bedrockCfg supplies the Bedrock-specific runtime config and
// resolves the AWS credentials provider once at construction.
func NewBedrock(ctx context.Context, cfg config.Anthropic, bedrockCfg config.AWSBedrock) (*Bedrock, error) {
	if cfg.Name == "" {
		cfg.Name = config.ProviderBedrock
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = bedrockCfg.BaseURL
	}
	if cfg.CircuitBreaker != nil {
		cfg.CircuitBreaker.IsFailure = anthropicIsFailure
		cfg.CircuitBreaker.OpenErrorResponse = bedrockOpenErrorResponse
	}

	runtime, err := buildBedrockRuntime(ctx, bedrockCfg)
	if err != nil {
		return nil, err
	}
	p := &Bedrock{cfg: cfg, runtime: runtime}
	if p.isMantle() {
		base, err := url.Parse(cfg.BaseURL)
		if err != nil {
			return nil, xerrors.Errorf("parse mantle base URL: %w", err)
		}
		// ReverseProxy joins the base and route by merging exactly one slash.
		p.basePath = strings.TrimSuffix(base.EscapedPath(), "/")
	}
	return p, nil
}

func (*Bedrock) Type() string {
	return config.ProviderBedrock
}

func (p *Bedrock) Name() string {
	return p.cfg.Name
}

func (*Bedrock) Enabled() bool { return true }

func (p *Bedrock) RoutePrefix() string {
	return fmt.Sprintf("/%s", p.Name())
}

func (p *Bedrock) isMantle() bool {
	return p.runtime.Cfg.ResolvedProtocol() == config.BedrockProtocolMantle
}

// BridgedRoutes limits inference to POST. InvokeModel only supports Messages.
func (p *Bedrock) BridgedRoutes() []Route {
	messagesRoute := Route{Method: http.MethodPost, Path: routeMessages}
	if !p.isMantle() {
		messagesRoute.RequiresTranslation = true
		return []Route{messagesRoute}
	}
	return []Route{
		messagesRoute,
		{Method: http.MethodPost, Path: routeBedrockChatCompletions},
		{Method: http.MethodPost, Path: routeBedrockResponses},
	}
}

// PassthroughRoutes limits each route to the method its operation needs.
// Mantle sends these requests with the provider's AWS credentials, so other
// methods and routes must not reach the upstream.
func (p *Bedrock) PassthroughRoutes() []Route {
	if !p.isMantle() {
		return nil
	}
	return []Route{
		{Method: http.MethodGet, Path: routeBedrockModels},
		{Method: http.MethodGet, Path: routeBedrockModels + "/"}, // See https://pkg.go.dev/net/http#hdr-Trailing_slash_redirection-ServeMux.
		{Method: http.MethodPost, Path: routeBedrockCountTokens},
	}
}

func (p *Bedrock) CreateInterceptor(_ http.ResponseWriter, r *http.Request, tracer trace.Tracer) (intr intercept.Interceptor, outErr error) {
	id := uuid.New()
	_, span := tracer.Start(r.Context(), "Intercept.CreateInterceptor")
	defer tracing.EndSpanErr(span, &outErr)

	path := strings.TrimPrefix(r.URL.Path, p.RoutePrefix())

	switch {
	case path == routeMessages:
		intr, outErr = p.createMessagesInterceptor(id, r, tracer)
	case path == routeBedrockChatCompletions && p.isMantle():
		intr, outErr = p.createChatCompletionsInterceptor(id, r, tracer)
	case path == routeBedrockResponses && p.isMantle():
		intr, outErr = p.createResponsesInterceptor(id, r, tracer)
	default:
		span.SetStatus(codes.Error, "unknown route: "+r.URL.Path)
		return nil, ErrUnknownRoute
	}

	if intr != nil {
		span.SetAttributes(intr.TraceAttributes(r)...)
	}

	return intr, outErr
}

// CreateExtractor returns nil. No Bedrock route has an extractor yet.
func (*Bedrock) CreateExtractor(string, slog.Logger) extractors.Extractor { return nil }

// createMessagesInterceptor builds a messages interceptor wired to the full
// Bedrock runtime. The runtime carries the InvokeModel remap config and the
// SigV4 signing credentials.
func (p *Bedrock) createMessagesInterceptor(id uuid.UUID, r *http.Request, tracer trace.Tracer) (intercept.Interceptor, error) {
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
		BaseURL:          p.cfg.BaseURL,
		HTTPClient:       p.cfg.HTTPClient,
		APIDumpDir:       p.cfg.APIDumpDir,
		ActorHeaderNames: p.cfg.ActorHeaderNames,
	}
	cred, err := p.ResolveCredential(r)
	if err != nil {
		return nil, xerrors.Errorf("resolve credential: %w", err)
	}

	var interceptor intercept.Interceptor
	if reqPayload.Stream() {
		interceptor = messages.NewStreamingInterceptor(id, reqPayload, cfg, cred, p.runtime, r.Header, tracer)
	} else {
		interceptor = messages.NewBlockingInterceptor(id, reqPayload, cfg, cred, p.runtime, r.Header, tracer)
	}
	return interceptor, nil
}

// createChatCompletionsInterceptor builds a chatcompletions interceptor wired
// to the Bedrock mantle runtime. It mirrors the OpenAI provider's dispatch:
// decode ChatCompletionNewParamsWrapper from r.Body, then pick streaming vs
// blocking. The bedrock runtime carries the SigV4 signing middleware.
func (p *Bedrock) createChatCompletionsInterceptor(id uuid.UUID, r *http.Request, tracer trace.Tracer) (intercept.Interceptor, error) {
	var req chatcompletions.ChatCompletionNewParamsWrapper
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return nil, xerrors.Errorf("unmarshal request body: %w", err)
	}

	cfg := p.bedrockInterceptConfig()
	cred, err := p.ResolveCredential(r)
	if err != nil {
		return nil, xerrors.Errorf("resolve credential: %w", err)
	}

	var interceptor intercept.Interceptor
	if req.Stream {
		interceptor = chatcompletions.NewBedrockStreamingInterceptor(id, &req, cfg, cred, p.mantleConfig(), r.Header, tracer)
	} else {
		interceptor = chatcompletions.NewBedrockBlockingInterceptor(id, &req, cfg, cred, p.mantleConfig(), r.Header, tracer)
	}
	return interceptor, nil
}

// createResponsesInterceptor builds a responses interceptor wired to the
// Bedrock mantle runtime. It mirrors the OpenAI provider's dispatch: read
// r.Body then parse via responses.NewRequestPayload, then pick streaming vs
// blocking.
func (p *Bedrock) createResponsesInterceptor(id uuid.UUID, r *http.Request, tracer trace.Tracer) (intercept.Interceptor, error) {
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, xerrors.Errorf("read body: %w", err)
	}
	reqPayload, err := responses.NewRequestPayload(payload)
	if err != nil {
		return nil, xerrors.Errorf("unmarshal request body: %w", err)
	}

	cfg := p.bedrockInterceptConfig()
	cred, err := p.ResolveCredential(r)
	if err != nil {
		return nil, xerrors.Errorf("resolve credential: %w", err)
	}

	var interceptor intercept.Interceptor
	if reqPayload.Stream() {
		interceptor = responses.NewBedrockStreamingInterceptor(id, reqPayload, cfg, cred, p.mantleConfig(), r.Header, tracer)
	} else {
		interceptor = responses.NewBedrockBlockingInterceptor(id, reqPayload, cfg, cred, p.mantleConfig(), r.Header, tracer)
	}
	return interceptor, nil
}

// mantleConfig narrows the provider's full Bedrock runtime to the fields the
// OpenAI-shaped interceptors use.
func (p *Bedrock) mantleConfig() *awssig.MantleConfig {
	return &awssig.MantleConfig{
		BaseURL: p.runtime.Cfg.BaseURL,
		Region:  p.runtime.Cfg.Region,
		Creds:   p.runtime.Creds,
	}
}

// bedrockInterceptConfig builds the per-request intercept.Config for Bedrock
// mantle OpenAI routes. The effective upstream base URL is resolved per-model
// inside the interceptor via awssig.MantleBaseURL. cfg.BaseURL remains
// the Bedrock runtime base URL so provider-specific request transforms inspect
// the actual upstream.
func (p *Bedrock) bedrockInterceptConfig() intercept.Config {
	return intercept.Config{
		ProviderName:     p.Name(),
		BaseURL:          p.runtime.Cfg.BaseURL,
		HTTPClient:       p.cfg.HTTPClient,
		APIDumpDir:       p.cfg.APIDumpDir,
		ActorHeaderNames: p.cfg.ActorHeaderNames,
	}
}

// ResolveCredential determines the upstream credential for a request. Bedrock
// authenticates via AWS signing, so when no BYOK header is present it returns
// the Bedrock credential backed by the runtime's access key. BYOK
// X-Api-Key/Authorization headers are honored for users who bring their own
// key.
// Coder authentication credentials must already have been removed from the
// request.
func (p *Bedrock) ResolveCredential(r *http.Request) (credential.Credential, error) {
	if apiKey := r.Header.Get(aibheaders.AuthHeaderXAPIKey); apiKey != "" {
		return credential.BYOK{Secret: apiKey, Header: aibheaders.AuthHeaderXAPIKey}, nil
	}
	if token := aibheaders.ExtractBearerToken(r.Header.Get(aibheaders.AuthHeaderAuthorization)); token != "" {
		return credential.BYOK{Secret: token, Header: aibheaders.AuthHeaderAuthorization}, nil
	}
	return credential.AWSSigV4{AccessKey: p.runtime.Cfg.AccessKey}, nil
}

func (p *Bedrock) BaseURL() string {
	return p.cfg.BaseURL
}

// ResolveUpstreamAuth forwards a user key as a Mantle bearer token. It rejects
// requests that need the provider's AWS credentials until the proxy can route
// and sign Mantle requests for the selected model.
func (p *Bedrock) ResolveUpstreamAuth(r *http.Request, _ slog.Logger) (*UpstreamAuth, error) {
	cred, err := p.ResolveCredential(r)
	if err != nil {
		return nil, err
	}
	byok, ok := credential.AsBYOK(cred)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	authenticate := awssig.MantleAuthMiddleware(p.runtime.Creds, p.runtime.Cfg.Region, byok.Secret)
	return &UpstreamAuth{
		kind: cred.Kind(),
		hint: cred.Hint(),
		wrap: func(inner http.RoundTripper, _ string) http.RoundTripper {
			return upstreamTransport(func(req *http.Request) (*http.Response, error) {
				return awssig.RoundTrip(inner, req, authenticate)
			})
		},
	}, nil
}

// WrapPassthroughTransport authenticates Mantle requests. InvokeModel does
// not serve the passthrough routes and must not sign them.
func (p *Bedrock) WrapPassthroughTransport(inner http.RoundTripper) http.RoundTripper {
	if !p.isMantle() {
		return inner
	}
	return &mantleTransport{inner: inner, provider: p}
}

type mantleTransport struct {
	inner    http.RoundTripper
	provider *Bedrock
}

func (t *mantleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return awssig.RoundTrip(t.inner, req, t.authenticate)
}

// rewritePath resolves the final Mantle path before signing.
func (t *mantleTransport) rewritePath(req *http.Request) error {
	escapedRoute, ok := strings.CutPrefix(req.URL.EscapedPath(), t.provider.basePath)
	if !ok {
		return ErrUnknownRoute
	}
	// Match the same decoded route names as http.ServeMux.
	route, err := url.PathUnescape(escapedRoute)
	if err != nil {
		return xerrors.Errorf("mantle route: %w", err)
	}

	// See the URL layout in package awssig.
	var upstreamBasePath string
	switch {
	case route == routeBedrockCountTokens:
		upstreamBasePath = awssig.MantleMessagesBasePath(t.provider.basePath)
	case route == routeBedrockModels || strings.HasPrefix(route, routeBedrockModels+"/"):
		upstreamBasePath = awssig.MantleBasePath(t.provider.basePath, "")
		// Model IDs can contain escaped slashes. Keep them inside their segment.
		route = escapedRoute
	default:
		return ErrUnknownRoute
	}

	req.URL.RawPath = upstreamBasePath + route
	path, err := url.PathUnescape(req.URL.RawPath)
	if err != nil {
		return xerrors.Errorf("mantle path: %w", err)
	}
	req.URL.Path = path
	trace.SpanFromContext(req.Context()).SetAttributes(attribute.String(tracing.PassthroughUpstreamURL, req.URL.String()))
	return nil
}

func (t *mantleTransport) authenticate(req *http.Request, next utils.SDKMiddlewareNext) (*http.Response, error) {
	if err := t.rewritePath(req); err != nil {
		return nil, err
	}

	cred, err := t.provider.ResolveCredential(req)
	if err != nil {
		return nil, xerrors.Errorf("resolve bedrock credential: %w", err)
	}
	byok, _ := credential.AsBYOK(cred)
	// Strip client auth and forwarding headers that proxies may change after signing.
	req.Header = aibheaders.PrepareClientHeaders(req.Header)
	runtime := t.provider.runtime
	return awssig.MantleAuthMiddleware(runtime.Creds, runtime.Cfg.Region, byok.Secret)(req, next)
}

func (*Bedrock) AuthHeader() string {
	return aibheaders.AuthHeaderXAPIKey
}

// KeyPool returns nil. Bedrock authenticates via AWS signing, not a key pool.
func (*Bedrock) KeyPool() *keypool.Pool {
	return nil
}

func (*Bedrock) KeyFailoverConfig(_ slog.Logger) keypool.KeyFailoverConfig {
	// No key pool: the KeyFailoverTransport short-circuits. Bedrock uses AWS
	// signing rather than bearer-key failover.
	return keypool.KeyFailoverConfig{}
}

func (p *Bedrock) CircuitBreakerConfig() *config.CircuitBreaker {
	return p.cfg.CircuitBreaker
}

func (p *Bedrock) APIDumpDir() string {
	return p.cfg.APIDumpDir
}

func (p *Bedrock) ActorHeaderNames() map[string]string {
	return p.cfg.ActorHeaderNames
}

// CategorizeError tries the Anthropic error categorizer first (the messages
// route) and falls back to the OpenAI categorizer (the chat-completions and
// responses routes), mirroring how copilot falls back across categorizers.
func (*Bedrock) CategorizeError(err error) *recorder.ErrorType {
	if t := categorizeAnthropicError(err); t != nil {
		return t
	}
	return categorizeOpenAIError(err)
}
