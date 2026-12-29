package provider

import (
	"context"
	"encoding/json"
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
	aibcontext "github.com/coder/coder/v2/aibridge/context"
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
	_ ProxyForwarder              = &Bedrock{}
)

// Bedrock implements the Provider interface for AWS Bedrock. It serves the
// native Anthropic Messages route under both the invoke-model and mantle
// protocols, and the OpenAI-shaped chat-completions and responses routes under
// mantle only. A user Bedrock API key takes precedence over AWS signing.
type Bedrock struct {
	cfg     config.Anthropic
	runtime *messages.BedrockRuntime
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
	return &Bedrock{cfg: cfg, runtime: runtime}, nil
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

// CreateExtractor selects the extractor for the requested Mantle API.
func (p *Bedrock) CreateExtractor(path string, logger slog.Logger) extractors.Extractor {
	if !p.isMantle() {
		return nil
	}
	switch path {
	case p.RoutePrefix() + routeMessages:
		return extractors.NewMessages(logger)
	case p.RoutePrefix() + routeBedrockChatCompletions:
		return extractors.NewChatCompletions()
	case p.RoutePrefix() + routeBedrockResponses:
		return extractors.NewResponses(logger)
	}
	return nil
}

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

// CheckProxyForwarding allows Mantle in proxy mode. InvokeModel requires
// wire format conversion even when the client supplies a key.
func (p *Bedrock) CheckProxyForwarding() error {
	if p.isMantle() {
		return nil
	}
	return xerrors.Errorf("bedrock protocol %q is not supported in proxy mode", p.runtime.Cfg.ResolvedProtocol())
}

// WrapPassthroughTransport authenticates Mantle requests. InvokeModel does
// not serve the passthrough routes and must not sign them.
func (p *Bedrock) WrapPassthroughTransport(inner http.RoundTripper) http.RoundTripper {
	if !p.isMantle() {
		return inner
	}
	// Both proxy handlers validate the base URL before wrapping the transport.
	base, err := url.Parse(p.BaseURL())
	if err != nil {
		return inner
	}
	return &mantleTransport{
		inner:    inner,
		provider: p,
		basePath: strings.TrimSuffix(base.EscapedPath(), "/"),
		rootPath: awssig.TrimMantleSegments(base.EscapedPath()),
	}
}

type mantleTransport struct {
	inner    http.RoundTripper
	provider *Bedrock
	basePath string // Escaped path configured on the reverse proxy.
	rootPath string // basePath without its vendor suffix.
	model    string // Selects the vendor path of the OpenAI routes. Set by ForModel.
}

// ForModel returns a request-local copy that shares the underlying connections.
func (t *mantleTransport) ForModel(model string) http.RoundTripper {
	transport := *t
	transport.model = model
	return &transport
}

func (t *mantleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return awssig.RoundTrip(t.inner, req, t.authenticate)
}

// rewritePath maps the provider route in req to its Mantle path. The base URL
// may carry any vendor suffix, so every path is rebuilt from the Mantle root.
// It runs before authentication, so the signature covers the final path.
// It reports whether the route is a passthrough one.
func (t *mantleTransport) rewritePath(req *http.Request) (passthrough bool, err error) {
	route, ok := strings.CutPrefix(req.URL.EscapedPath(), t.basePath)
	if !ok {
		return false, ErrUnknownRoute
	}

	var upstream string
	switch {
	// Messages API: under /anthropic for every model.
	case route == routeMessages:
		upstream = awssig.MantleAnthropicPath + route
	case route == routeBedrockCountTokens:
		upstream = awssig.MantleAnthropicPath + route
		passthrough = true

	// OpenAI-shaped APIs: under the model's vendor path, such as /openai/v1.
	// It already includes the version where one is required, so the route's
	// own is dropped.
	case route == routeBedrockChatCompletions || route == routeBedrockResponses:
		upstream = awssig.MantlePathForModel(t.model) + strings.TrimPrefix(route, bedrockOpenAIPrefix)

	// Model discovery: at the Mantle root.
	case route == routeBedrockModels || strings.HasPrefix(route, routeBedrockModels+"/"):
		upstream = route
		passthrough = true

	// Any other route must not reach the upstream with gateway credentials.
	default:
		return false, ErrUnknownRoute
	}

	req.URL.RawPath = t.rootPath + upstream
	if req.URL.Path, err = url.PathUnescape(req.URL.RawPath); err != nil {
		return false, xerrors.Errorf("mantle path: %w", err)
	}
	// The passthrough span already holds the upstream URL from before this
	// rewrite, so replace it with the final one. Bridged requests have no
	// such span.
	if passthrough {
		trace.SpanFromContext(req.Context()).SetAttributes(attribute.String(tracing.PassthroughUpstreamURL, req.URL.String()))
	}
	return passthrough, nil
}

func (t *mantleTransport) authenticate(req *http.Request, next utils.SDKMiddlewareNext) (*http.Response, error) {
	passthrough, err := t.rewritePath(req)
	if err != nil {
		return nil, err
	}
	cred, err := t.provider.ResolveCredential(req)
	if err != nil {
		return nil, xerrors.Errorf("resolve bedrock credential: %w", err)
	}
	byok, _ := credential.AsBYOK(cred)

	// Strip client auth and forwarding headers that proxies may change after signing.
	req.Header = aibheaders.PrepareClientHeaders(req.Header)
	// Bridged requests carry the actor's identity, as in interception mode.
	if !passthrough {
		aibheaders.SetActorHeaders(req.Header, t.provider.cfg.ActorHeaderNames, aibcontext.ActorFromContext(req.Context()))
	}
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

// CategorizeError tries the Anthropic error categorizer first (the messages
// route) and falls back to the OpenAI categorizer (the chat-completions and
// responses routes), mirroring how copilot falls back across categorizers.
func (*Bedrock) CategorizeError(err error) *recorder.ErrorType {
	if t := categorizeAnthropicError(err); t != nil {
		return t
	}
	return categorizeOpenAIError(err)
}
