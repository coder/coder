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
)

// Bedrock Mantle OpenAI protocol routes. The Bedrock provider bridges these
// only under the mantle protocol; the invoke-model protocol serves messages
// only, enforced in CreateInterceptor.
const (
	routeBedrockChatCompletions = "/v1/chat/completions"
	routeBedrockResponses       = "/v1/responses"
)

// routeBedrockModels is the passthrough route for model discovery. Mantle
// serves it from the endpoint root, not under a vendor path segment.
const routeBedrockModels = "/v1/models"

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
	cfg     config.Anthropic
	runtime messages.BedrockRuntime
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

	awsCfg, err := buildBedrockCredentials(ctx, bedrockCfg)
	if err != nil {
		return nil, xerrors.Errorf("build bedrock credentials: %w", err)
	}
	runtimeCfg := bedrockCfg
	// awsCfg.Region is bedrockCfg.Region if provided; otherwise, it is
	// resolved from the environment via awsconfig.LoadDefaultConfig.
	if runtimeCfg.Region == "" {
		runtimeCfg.Region = awsCfg.Region
	}
	if err := runtimeCfg.Validate(); err != nil {
		return nil, xerrors.Errorf("bedrock config: %w", err)
	}

	return &Bedrock{
		cfg:     cfg,
		runtime: messages.BedrockRuntime{Cfg: runtimeCfg, Creds: awsCfg.Credentials},
	}, nil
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

// BridgedRoutes returns all three routes for mux registration. Both the
// invoke-model and mantle protocols serve the messages route; the OpenAI
// routes are guarded in CreateInterceptor so an invoke-model provider still
// answers messages but returns ErrUnknownRoute for the OpenAI routes.
func (*Bedrock) BridgedRoutes() []string {
	return []string{routeMessages, routeBedrockChatCompletions, routeBedrockResponses}
}

// PassthroughRoutes limits each route to the method its operation needs.
// Mantle sends these requests with the provider's AWS credentials, so other
// methods and routes must not reach the upstream.
func (*Bedrock) PassthroughRoutes() []Route {
	return []Route{
		{Method: http.MethodGet, Path: routeBedrockModels},
		{Method: http.MethodGet, Path: routeBedrockModels + "/"}, // See https://pkg.go.dev/net/http#hdr-Trailing_slash_redirection-ServeMux.
		{Method: http.MethodPost, Path: "/v1/messages/count_tokens"},
	}
}

func (p *Bedrock) CreateInterceptor(_ http.ResponseWriter, r *http.Request, tracer trace.Tracer) (intr intercept.Interceptor, outErr error) {
	id := uuid.New()
	_, span := tracer.Start(r.Context(), "Intercept.CreateInterceptor")
	defer tracing.EndSpanErr(span, &outErr)

	path := strings.TrimPrefix(r.URL.Path, p.RoutePrefix())

	switch path {
	case routeMessages:
		intr, outErr = p.createMessagesInterceptor(id, r, tracer)
	case routeBedrockChatCompletions:
		// The OpenAI routes only make sense for mantle. InvokeModel keeps
		// messages-only behavior through this guard rather than BridgedRoutes,
		// because BridgedRoutes is also used for mux registration and an
		// invoke-model provider must still not 404 on messages.
		//
		if p.runtime.Cfg.ResolvedProtocol() != config.BedrockProtocolMantle {
			span.SetStatus(codes.Error, "unknown route: "+r.URL.Path)
			return nil, ErrUnknownRoute
		}
		intr, outErr = p.createChatCompletionsInterceptor(id, r, tracer)
	case routeBedrockResponses:
		if p.runtime.Cfg.ResolvedProtocol() != config.BedrockProtocolMantle {
			span.SetStatus(codes.Error, "unknown route: "+r.URL.Path)
			return nil, ErrUnknownRoute
		}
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
		interceptor = messages.NewStreamingInterceptor(id, reqPayload, cfg, cred, &p.runtime, r.Header, tracer)
	} else {
		interceptor = messages.NewBlockingInterceptor(id, reqPayload, cfg, cred, &p.runtime, r.Header, tracer)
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
// inside the interceptor via awssig.BaseURLForModel. cfg.BaseURL remains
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

// WrapPassthroughTransport authenticates Mantle requests. InvokeModel does
// not serve the passthrough routes and must not sign them.
func (p *Bedrock) WrapPassthroughTransport(inner http.RoundTripper) http.RoundTripper {
	if p.runtime.Cfg.ResolvedProtocol() != config.BedrockProtocolMantle {
		return inner
	}
	// Both proxy handlers validate the base URL before wrapping the transport.
	base, err := url.Parse(p.BaseURL())
	if err != nil {
		return inner
	}
	return &mantleTransport{inner: inner, provider: p, basePath: strings.TrimSuffix(base.EscapedPath(), "/")}
}

type mantleTransport struct {
	inner    http.RoundTripper
	provider *Bedrock
	basePath string
}

func (t *mantleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())

	// The inner transport owns the body once the request reaches it.
	forwarded := false
	defer func() {
		if !forwarded && req.Body != nil {
			_ = req.Body.Close()
		}
	}()

	return t.authenticate(req, func(req *http.Request) (*http.Response, error) {
		forwarded = true
		return t.inner.RoundTrip(req)
	})
}

func (t *mantleTransport) authenticate(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	// Discovery uses the Mantle root, not the vendor endpoint. Preserve any
	// escaped proxy prefix and finish rewriting before signing the request.
	route, ok := strings.CutPrefix(req.URL.EscapedPath(), t.basePath)
	if ok && (route == routeBedrockModels || strings.HasPrefix(route, routeBedrockModels+"/")) {
		req.URL.RawPath = awssig.TrimMantleSegments(t.basePath) + route
		path, err := url.PathUnescape(req.URL.RawPath)
		if err != nil {
			return nil, xerrors.Errorf("mantle models path: %w", err)
		}
		req.URL.Path = path
		trace.SpanFromContext(req.Context()).SetAttributes(attribute.String(tracing.PassthroughUpstreamURL, req.URL.String()))
	}

	cred, err := t.provider.ResolveCredential(req)
	if err != nil {
		return nil, xerrors.Errorf("resolve bedrock credential: %w", err)
	}
	byok, _ := credential.AsBYOK(cred)
	// Strip client auth and forwarding headers that proxies may change after signing.
	req.Header = aibheaders.PrepareClientHeaders(req.Header)
	awssig.AppendPRMUserAgent(req)
	if byok.Secret != "" {
		return awssig.BearerMiddleware(byok.Secret)(req, next)
	}
	runtime := t.provider.runtime
	return awssig.SignMiddleware(runtime.Creds, runtime.Cfg.Region, awssig.ServiceBedrockMantle)(req, next)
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
