package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/openai/openai-go/v3"
	oairesponses "github.com/openai/openai-go/v3/responses"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/extractors"
	aibheaders "github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/chatcompletions"
	"github.com/coder/coder/v2/aibridge/intercept/responses"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/tracing"
)

const (
	routeChatCompletions = "/chat/completions" // https://platform.openai.com/docs/api-reference/chat
	routeResponses       = "/responses"        // https://platform.openai.com/docs/api-reference/responses
)

var openAIOpenErrorResponse = func() []byte {
	return []byte(`{"error":{"message":"circuit breaker is open","type":"server_error","code":"service_unavailable"}}`)
}

// OpenAI stream errors report an error type rather than an HTTP status.
var openAIStreamErrorCategories = map[string]recorder.ErrorType{
	intercept.OpenAIErrTypeInvalidRequest: recorder.ErrorTypeBadRequest,
	intercept.OpenAIErrTypeRateLimit:      recorder.ErrorTypeRateLimited,
	intercept.OpenAIErrTypeAPI:            recorder.ErrorTypeServerError,
	intercept.OpenAIErrTypeServer:         recorder.ErrorTypeServerError,
}

// The Responses API reports failures in successful HTTP responses by code.
var openAIResponseErrorCategories = map[oairesponses.ResponseErrorCode]recorder.ErrorType{
	oairesponses.ResponseErrorCodeServerError:           recorder.ErrorTypeServerError,
	oairesponses.ResponseErrorCodeRateLimitExceeded:     recorder.ErrorTypeRateLimited,
	oairesponses.ResponseErrorCodeVectorStoreTimeout:    recorder.ErrorTypeTimeout,
	oairesponses.ResponseErrorCodeInvalidPrompt:         recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeDataResidencyMismatch: recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeBioPolicy:             recorder.ErrorTypeBadRequest,
	// https://github.com/openai/openai-go/blob/v4.15.0/responses/response.go#L9942
	"misalignment_policy_violation": recorder.ErrorTypeBadRequest,

	// Rejected input images.
	oairesponses.ResponseErrorCodeInvalidImage:                recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeInvalidImageFormat:          recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeInvalidBase64Image:          recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeInvalidImageURL:             recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeImageTooLarge:               recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeImageTooSmall:               recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeImageParseError:             recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeImageContentPolicyViolation: recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeInvalidImageMode:            recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeImageFileTooLarge:           recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeUnsupportedImageMediaType:   recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeEmptyImageFile:              recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeFailedToDownloadImage:       recorder.ErrorTypeBadRequest,
	oairesponses.ResponseErrorCodeImageFileNotFound:           recorder.ErrorTypeBadRequest,

	// Additional response.failed codes recognized by Codex:
	// https://github.com/openai/codex/blob/ef93530497d835e5eb4f209b96ba2b8678d2859d/codex-rs/codex-api/src/sse/responses_error.rs#L55-L93
	// https://github.com/openai/codex/blob/ef93530497d835e5eb4f209b96ba2b8678d2859d/codex-rs/codex-api/src/error.rs#L170-L293
	"server_is_overloaded":        recorder.ErrorTypeOverloaded,
	"policy_capacity_unavailable": recorder.ErrorTypeOverloaded,
	"slow_down":                   recorder.ErrorTypeRateLimited,
	// Codex treats unavailable Flex capacity as HTTP 429, not 503.
	"flex_unavailable": recorder.ErrorTypeRateLimited,

	// Codex groups plan exclusions with exhausted quotas.
	// https://github.com/openai/codex/blob/ef93530497d835e5eb4f209b96ba2b8678d2859d/codex-rs/protocol/src/error.rs#L644-L646
	"insufficient_quota":                recorder.ErrorTypeRateLimited,
	"credit_balance_exhausted":          recorder.ErrorTypeRateLimited,
	"usage_not_included":                recorder.ErrorTypeRateLimited,
	"api_key_spend_limit_exceeded":      recorder.ErrorTypeRateLimited,
	"project_spend_limit_exceeded":      recorder.ErrorTypeRateLimited,
	"organization_spend_limit_exceeded": recorder.ErrorTypeRateLimited,
	// Codex treats session budgets as HTTP 400, unlike spend limits (429).
	"budget_reached": recorder.ErrorTypeBadRequest,

	"inference_hook_denied":                recorder.ErrorTypeUnauthorized,
	"access_program_not_enabled":           recorder.ErrorTypeUnauthorized,
	"daybreak_red_strong_session_required": recorder.ErrorTypeUnauthorized,
	"invalid_access_program":               recorder.ErrorTypeBadRequest,
	"unsupported_access_program":           recorder.ErrorTypeBadRequest,
	"context_length_exceeded":              recorder.ErrorTypeBadRequest,
	"content_policy_violation":             recorder.ErrorTypeBadRequest,
	"cyber_policy":                         recorder.ErrorTypeBadRequest,
	"model_not_found":                      recorder.ErrorTypeBadRequest,

	"audio_too_large":           recorder.ErrorTypeBadRequest,
	"audio_too_short":           recorder.ErrorTypeBadRequest,
	"invalid_audio":             recorder.ErrorTypeBadRequest,
	"invalid_audio_data":        recorder.ErrorTypeBadRequest,
	"invalid_audio_format":      recorder.ErrorTypeBadRequest,
	"missing_audio_sample_rate": recorder.ErrorTypeBadRequest,
}

var _ Provider = &OpenAI{}

// OpenAI allows for interactions with the OpenAI API.
type OpenAI struct {
	cfg            config.OpenAI
	circuitBreaker *config.CircuitBreaker
}

func NewOpenAI(cfg config.OpenAI) *OpenAI {
	if cfg.Name == "" {
		cfg.Name = config.ProviderOpenAI
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1/"
	}
	if cfg.CircuitBreaker != nil {
		cfg.CircuitBreaker.OpenErrorResponse = openAIOpenErrorResponse
	}

	return &OpenAI{
		cfg:            cfg,
		circuitBreaker: cfg.CircuitBreaker,
	}
}

func (*OpenAI) Type() string {
	return config.ProviderOpenAI
}

func (p *OpenAI) Name() string {
	return p.cfg.Name
}

func (*OpenAI) Enabled() bool { return true }

func (p *OpenAI) RoutePrefix() string {
	// Route prefix includes version to match default OpenAI base URL.
	// More detailed explanation: https://github.com/coder/aibridge/pull/174#discussion_r2782320152
	return fmt.Sprintf("/%s/v1", p.Name())
}

func (*OpenAI) BridgedRoutes() []Route {
	return []Route{
		{Path: routeChatCompletions},
		{Path: routeResponses},
	}
}

// PassthroughRoutes define the routes which are not currently intercepted
// but must be passed through to the upstream.
// The /v1/completions legacy API is deprecated and will not be passed through.
// See https://platform.openai.com/docs/api-reference/completions.
func (*OpenAI) PassthroughRoutes() []Route {
	return []Route{
		// See https://pkg.go.dev/net/http#hdr-Trailing_slash_redirection-ServeMux.
		// but without non trailing slash route requests to `/v1/conversations` are going to catch all
		{Path: "/conversations"},
		{Path: "/conversations/"},
		// Read-only: DELETE removes a fine-tuned model, which a centralized
		// key must not do for a user. The other subtrees serve several
		// methods, so they accept all of them.
		{Method: http.MethodGet, Path: "/models"},
		{Method: http.MethodGet, Path: "/models/"},
		{Path: "/responses/"}, // Forwards other responses API endpoints, eg: https://platform.openai.com/docs/api-reference/responses/get
	}
}

func (p *OpenAI) CreateInterceptor(_ http.ResponseWriter, r *http.Request, tracer trace.Tracer) (_ intercept.Interceptor, outErr error) {
	id := uuid.New()

	_, span := tracer.Start(r.Context(), "Intercept.CreateInterceptor")
	defer tracing.EndSpanErr(span, &outErr)

	var interceptor intercept.Interceptor

	cfg := intercept.Config{
		ProviderName:     p.Name(),
		BaseURL:          p.cfg.BaseURL,
		HTTPClient:       p.cfg.HTTPClient,
		APIDumpDir:       p.cfg.APIDumpDir,
		ActorHeaderNames: p.cfg.ActorHeaderNames,
	}
	cred, err := p.ResolveCredential(r)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return nil, xerrors.Errorf("resolve credential: %w", err)
	}

	path := strings.TrimPrefix(r.URL.Path, p.RoutePrefix())
	switch path {
	case routeChatCompletions:
		var req chatcompletions.ChatCompletionNewParamsWrapper
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, xerrors.Errorf("unmarshal request body: %w", err)
		}

		if req.Stream {
			interceptor = chatcompletions.NewStreamingInterceptor(id, &req, cfg, cred, r.Header, tracer)
		} else {
			interceptor = chatcompletions.NewBlockingInterceptor(id, &req, cfg, cred, r.Header, tracer)
		}

	case routeResponses:
		payload, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, xerrors.Errorf("read body: %w", err)
		}
		reqPayload, err := responses.NewRequestPayload(payload)
		if err != nil {
			return nil, xerrors.Errorf("unmarshal request body: %w", err)
		}
		if reqPayload.Stream() {
			interceptor = responses.NewStreamingInterceptor(id, reqPayload, cfg, cred, r.Header, tracer)
		} else {
			interceptor = responses.NewBlockingInterceptor(id, reqPayload, cfg, cred, r.Header, tracer)
		}

	default:
		span.SetStatus(codes.Error, "unknown route: "+r.URL.Path)
		return nil, ErrUnknownRoute
	}
	span.SetAttributes(interceptor.TraceAttributes(r)...)
	return interceptor, nil
}

// CreateExtractor serves the chat completions and responses routes.
func (p *OpenAI) CreateExtractor(path string, logger slog.Logger) extractors.Extractor {
	switch path {
	case p.RoutePrefix() + routeChatCompletions:
		return extractors.NewChatCompletions()
	case p.RoutePrefix() + routeResponses:
		return extractors.NewResponses(logger)
	}
	return nil
}

// ResolveCredential determines the upstream credential for a request.
// Coder authentication credentials must already have been removed from it.
// A remaining Authorization header is interpreted as a BYOK token. Otherwise
// the request uses the provider's centralized key pool with failover, which
// must be configured.
func (p *OpenAI) ResolveCredential(r *http.Request) (credential.Credential, error) {
	if token := aibheaders.ExtractBearerToken(r.Header.Get(aibheaders.AuthHeaderAuthorization)); token != "" {
		return credential.BYOK{Secret: token, Header: aibheaders.AuthHeaderAuthorization}, nil
	}
	if p.cfg.KeyPool == nil {
		return nil, ErrNoCredential
	}
	return &credential.CentralizedPool{Pool: p.cfg.KeyPool, Header: p.AuthHeader()}, nil
}

// ResolveUpstreamAuth binds the selected bearer token or key pool to the request.
func (p *OpenAI) ResolveUpstreamAuth(r *http.Request, logger slog.Logger) (*UpstreamAuth, error) {
	cred, err := p.ResolveCredential(r)
	if err != nil {
		return nil, err
	}
	return keyAuth(cred, p.KeyFailoverConfig(logger)), nil
}

func (p *OpenAI) BaseURL() string {
	return p.cfg.BaseURL
}

func (*OpenAI) AuthHeader() string {
	return "Authorization"
}

func (p *OpenAI) KeyPool() *keypool.Pool {
	return p.cfg.KeyPool
}

func (p *OpenAI) KeyFailoverConfig(logger slog.Logger) keypool.KeyFailoverConfig {
	return keypool.KeyFailoverConfig{
		Pool:   p.cfg.KeyPool,
		Logger: logger,
		IsBYOK: func(r *http.Request) bool {
			return r.Header.Get("Authorization") != ""
		},
		InjectAuthKey: func(h *http.Header, key string) {
			h.Set("Authorization", "Bearer "+key)
		},
		BuildKeyPoolResponse: func(keyPoolErr *keypool.Error) *http.Response {
			return intercept.ResponseErrorFromKeyPool(keyPoolErr).ToResponse()
		},
	}
}

func (p *OpenAI) CircuitBreakerConfig() *config.CircuitBreaker {
	return p.circuitBreaker
}

func (p *OpenAI) APIDumpDir() string {
	return p.cfg.APIDumpDir
}

func (p *OpenAI) ActorHeaderNames() map[string]string {
	return p.cfg.ActorHeaderNames
}

func (*OpenAI) CategorizeError(err error) *recorder.ErrorType {
	return categorizeOpenAIError(err)
}

// categorizeOpenAIError categorizes a terminal error from an OpenAI-compatible
// provider using the OpenAI response envelope and SDK error shapes. It returns
// nil when err is not an OpenAI-shaped error.
func categorizeOpenAIError(err error) *recorder.ErrorType {
	var status int
	var envErr *intercept.ResponseError
	var sdkErr *openai.Error
	switch {
	case errors.As(err, &envErr):
		status = envErr.StatusCode
		if status == 0 && envErr.ErrorObject != nil {
			if category, ok := openAIStreamErrorCategories[envErr.ErrorObject.Type]; ok {
				return &category
			}
			code := oairesponses.ResponseErrorCode(envErr.ErrorObject.Code)
			if category, ok := openAIResponseErrorCategories[code]; ok {
				return &category
			}
		}
	case errors.As(err, &sdkErr):
		status = sdkErr.StatusCode
	default:
		return nil
	}
	t := recorder.ErrorTypeFromStatus(status)
	// OpenAI returns 503 when its engine is overloaded, which is a more
	// explicit signal than a generic server error.
	// https://developers.openai.com/api/docs/guides/error-codes#api-errors
	if status == http.StatusServiceUnavailable {
		t = recorder.ErrorTypeOverloaded
	}
	return &t
}
