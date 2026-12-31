package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/codersdk"
)

type modelClientRequest struct {
	Chat         database.Chat
	ModelName    string
	UserAgent    string
	ExtraHeaders map[string]string
	CallConfig   codersdk.ChatModelCallConfig
}

type modelBuildOptions struct {
	ActiveAPIKeyID string
	RecordHTTP     bool
	StageModel     chatloop.StageModel
}

func newLanguageModel(
	providerHint string,
	modelName string,
	providerKeys chatprovider.ProviderAPIKeys,
	userAgent string,
	extraHeaders map[string]string,
	httpClient *http.Client,
	callConfig *codersdk.ChatModelCallConfig,
) (chatprovider.Model, error) {
	model, err := chatprovider.ModelFromConfig(
		providerHint,
		modelName,
		providerKeys,
		userAgent,
		extraHeaders,
		httpClient,
		callConfig,
	)
	if err != nil {
		return chatprovider.Model{}, err
	}
	if !model.Valid() {
		provider, resolvedModel, resolveErr := chatprovider.ResolveModelWithProviderHint(modelName, providerHint)
		if resolveErr != nil {
			return chatprovider.Model{}, resolveErr
		}
		return chatprovider.Model{}, xerrors.Errorf(
			"create model for %s/%s returned nil",
			provider,
			resolvedModel,
		)
	}
	return model, nil
}

const (
	aibridgeLocalBaseURL = "http://coder-aibridge"
	// aibridgePlaceholderAPIKey satisfies fantasy clients that require a
	// non-empty API key before aibridged resolves the real credential.
	aibridgePlaceholderAPIKey   = "coder-aibridge"
	aibridgeDelegatedBYOKMarker = "delegated"
)

type aiGatewayModelRoute struct {
	Provider          database.AIProviderSummary
	ModelProviderHint string
	ProviderAuth      aiGatewayProviderAuth
}

func newAIGatewayModelRoute(
	provider database.AIProviderSummary,
	modelProviderHint string,
	auth aiGatewayProviderAuth,
) aiGatewayModelRoute {
	return aiGatewayModelRoute{
		Provider:          provider,
		ModelProviderHint: modelProviderHint,
		ProviderAuth:      auth,
	}
}

type aiGatewayProviderAuth struct {
	Headers map[string]string
}

func (aiGatewayProviderAuth) String() string {
	return "aiGatewayProviderAuth{Headers:<redacted>}"
}

func (a aiGatewayProviderAuth) GoString() string {
	return a.String()
}

// stageSpanRoundTripper records a provider_attempt stage per round trip,
// so each retry gets its own span.
type stageSpanRoundTripper struct {
	base       http.RoundTripper
	stages     *chatloop.StageTracer
	stageModel chatloop.StageModel
}

var _ http.RoundTripper = (*stageSpanRoundTripper)(nil)

func (t *stageSpanRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, span := t.stages.Start(req.Context(), chatloop.StageProviderAttempt,
		attribute.String(chatloop.AttrHTTPMethod, req.Method),
	)
	span.SetModel(t.stageModel)
	if req.ContentLength > 0 {
		span.SetAttributes(attribute.Int64("http.request.body.size", req.ContentLength))
	}
	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	if resp != nil {
		span.SetAttributes(attribute.Int(chatloop.AttrHTTPStatusCode, resp.StatusCode))
		if err == nil && resp.StatusCode >= http.StatusBadRequest {
			err = xerrors.Errorf("provider returned status %d", resp.StatusCode)
			span.End(err)
			return resp, nil
		}
	}
	// Ends on response headers; the streamed body outlives this call.
	span.End(err)
	return resp, err
}

type aiGatewayRoundTripper struct {
	base         http.RoundTripper
	apiKeyID     string
	attribution  aibridge.Attribution
	providerAuth aiGatewayProviderAuth
}

func (t *aiGatewayRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := aibridge.WithDelegatedAttribution(aibridge.WithDelegatedAPIKeyID(req.Context(), t.apiKeyID), t.attribution)
	cloned := req.Clone(ctx)
	for name, value := range t.providerAuth.Headers {
		cloned.Header.Set(name, value)
	}
	if len(t.providerAuth.Headers) > 0 {
		cloned.Header.Set(aibridge.HeaderCoderToken, aibridgeDelegatedBYOKMarker)
	}
	return t.base.RoundTrip(cloned)
}

// UserProviderAvailability reports whether AI Gateway has credentials for a
// user's requests to provider: the user's own key when the deployment allows
// user keys, else the credentials AI Gateway holds.
func UserProviderAvailability(provider database.AIProviderSummary, userHasKey, allowBYOK bool) chatprovider.ProviderAvailability {
	switch {
	case allowBYOK && userHasKey, provider.HasKey, provider.KeylessAuth:
		return chatprovider.ProviderAvailability{Available: true}
	case allowBYOK:
		return chatprovider.ProviderAvailability{UnavailableReason: codersdk.ChatModelProviderUnavailableReasonUserAPIKeyRequired}
	default:
		return chatprovider.ProviderAvailability{UnavailableReason: codersdk.ChatModelProviderUnavailableMissingAPIKey}
	}
}

func (p *Server) newModel(
	_ context.Context,
	req modelClientRequest,
	route aiGatewayModelRoute,
	opts modelBuildOptions,
) (chatprovider.Model, error) {
	if route.Provider.ID == uuid.Nil {
		return chatprovider.Model{}, xerrors.New("AI Gateway routing requires a concrete AI provider")
	}
	if route.Provider.Name == "" {
		return chatprovider.Model{}, xerrors.New("AI Gateway routing requires an AI provider name")
	}
	if opts.ActiveAPIKeyID == "" {
		return chatprovider.Model{}, chaterror.WithClassification(
			xerrors.New("AI Gateway routing requires the active turn API key ID"),
			chaterror.ClassifiedError{
				Kind:      codersdk.ChatErrorKindMissingKey,
				Retryable: false,
				Detail:    "If this error persists after resending, please report it as a bug.",
			},
		)
	}

	// Use the trusted workspace binding and organization already persisted on
	// the chat.
	attr := aibridge.Attribution{DelegatedOrganizationID: req.Chat.OrganizationID}
	if req.Chat.WorkspaceID.Valid {
		attr.WorkspaceID = req.Chat.WorkspaceID.UUID
	}

	factoryPtr := p.aibridgeTransportFactory
	if factoryPtr == nil {
		return chatprovider.Model{}, xerrors.New("AI Gateway transport factory is not configured")
	}
	factory := factoryPtr.Load()
	if factory == nil || *factory == nil {
		return chatprovider.Model{}, xerrors.New("AI Gateway transport factory is not configured")
	}
	rt, err := (*factory).TransportFor(route.Provider.Name, aibridge.SourceAgents)
	if err != nil {
		return chatprovider.Model{}, xerrors.Errorf("create AI Gateway transport: %w", err)
	}
	baseRT := http.RoundTripper(&aiGatewayRoundTripper{
		base:         rt,
		apiKeyID:     opts.ActiveAPIKeyID,
		attribution:  attr,
		providerAuth: route.ProviderAuth,
	})
	if opts.RecordHTTP {
		baseRT = &chatdebug.RecordingTransport{Base: baseRT}
	}
	stageRT := &stageSpanRoundTripper{base: baseRT, stages: p.stages, stageModel: opts.StageModel}

	config := fantasyConfigForAIBridge(route.Provider.Type, req.ModelName)
	openAIConfig := req.CallConfig.OpenAIConfig
	// Force the use of the Responses API for Bedrock models inferred to the OpenAI client.
	if route.Provider.Type == database.AIProviderTypeBedrock &&
		config.ProviderHint == fantasyopenai.Name &&
		(openAIConfig == nil || openAIConfig.UseResponsesAPI == nil) {
		if openAIConfig == nil {
			openAIConfig = &codersdk.ChatModelOpenAIConfig{}
		}
		force := true
		openAIConfig.UseResponsesAPI = &force
	}
	extraHeaders := mergeConfigBetaHeaders(req.ExtraHeaders, config.ProviderHint, req.CallConfig)
	callConfig := req.CallConfig
	callConfig.OpenAIConfig = openAIConfig
	if !chatprovider.UsesOpenAIReasoningShape(route.Provider.Type, req.ModelName) {
		// The OpenAI-compatible client would give every model with the
		// override OpenAI's reasoning-model shape. Per-call options read
		// the override from the caller's config, not from this copy.
		callConfig.Capabilities.Reasoning = nil
	}
	model, err := newLanguageModel(
		config.ProviderHint,
		req.ModelName,
		config.Keys,
		req.UserAgent,
		extraHeaders,
		&http.Client{Transport: stageRT},
		&callConfig,
	)
	if err != nil {
		return chatprovider.Model{}, err
	}
	model = model.WithConfiguredProvider(string(route.Provider.Type))
	// Safe to mutate: the model has not sent a request yet.
	stageRT.stageModel.Provider = model.Provider()
	return model, nil
}

func coerceBedrockReasoningSummary(providerType database.AIProviderType, model string, callConfig codersdk.ChatModelCallConfig) codersdk.ChatModelCallConfig {
	if providerType != database.AIProviderTypeBedrock ||
		chatprovider.ClientProvider(providerType, model) != fantasyopenai.Name ||
		callConfig.ProviderOptions == nil || callConfig.ProviderOptions.OpenAI == nil ||
		callConfig.ProviderOptions.OpenAI.ReasoningSummary == nil ||
		*callConfig.ProviderOptions.OpenAI.ReasoningSummary == "auto" {
		return callConfig
	}

	// Mantle rejects concise/detailed with HTTP 400 and only accepts auto.
	// Coercing rather than dropping keeps configs portable to direct OpenAI
	// and allows summaries if AWS adds support later.
	providerOptions := *callConfig.ProviderOptions
	openAI := *providerOptions.OpenAI
	openAI.ReasoningSummary = new("auto")
	providerOptions.OpenAI = &openAI
	callConfig.ProviderOptions = &providerOptions
	return callConfig
}

func parseModelConfigOptions(configOptions json.RawMessage) (codersdk.ChatModelCallConfig, error) {
	var callConfig codersdk.ChatModelCallConfig
	if len(configOptions) == 0 {
		return callConfig, nil
	}
	if err := json.Unmarshal(configOptions, &callConfig); err != nil {
		return codersdk.ChatModelCallConfig{}, xerrors.Errorf("parse model config options: %w", err)
	}
	return callConfig, nil
}

// mergeConfigBetaHeaders never mutates extraHeaders; existing entries win
// over config-derived ones.
func mergeConfigBetaHeaders(
	extraHeaders map[string]string,
	providerHint string,
	callConfig codersdk.ChatModelCallConfig,
) map[string]string {
	betaHeaders := chatprovider.BetaHeadersFromCallConfig(providerHint, &callConfig)
	if len(betaHeaders) == 0 {
		return extraHeaders
	}
	merged := make(map[string]string, len(extraHeaders)+len(betaHeaders))
	for name, value := range betaHeaders {
		merged[name] = value
	}
	for name, value := range extraHeaders {
		merged[name] = value
	}
	return merged
}

type aibridgeFantasyConfig struct {
	ProviderHint string
	Keys         chatprovider.ProviderAPIKeys
}

func fantasyConfigForAIBridge(providerType database.AIProviderType, model string) aibridgeFantasyConfig {
	fantasyProvider := chatprovider.ClientProvider(providerType, model)
	baseURL := aibridgeLocalBaseURL + "/v1"
	if fantasyProvider == fantasyanthropic.Name {
		baseURL = aibridgeLocalBaseURL
	}
	return aibridgeFantasyConfig{
		ProviderHint: fantasyProvider,
		Keys: chatprovider.ProviderAPIKeys{
			ByProvider: map[string]string{
				fantasyProvider: aibridgePlaceholderAPIKey,
			},
			BaseURLByProvider: map[string]string{
				fantasyProvider: baseURL,
			},
		},
	}
}

// userProviderKey returns the owner's own key for a provider. It is empty when
// the deployment does not allow user keys or the owner has none.
func (p *Server) userProviderKey(ctx context.Context, ownerID uuid.UUID, providerID uuid.UUID) (string, error) {
	if !p.allowBYOK {
		return "", nil
	}
	userKey, err := p.db.GetUserAIProviderKeyByProviderID(ctx, database.GetUserAIProviderKeyByProviderIDParams{
		UserID:       ownerID,
		AIProviderID: providerID,
	})
	if xerrors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", xerrors.Errorf("get user AI provider key: %w", err)
	}
	return strings.TrimSpace(userKey.APIKey), nil
}

// providerAuthAvailable reports whether AI Gateway has credentials for the
// owner's requests to provider.
func (p *Server) providerAuthAvailable(ctx context.Context, ownerID uuid.UUID, provider database.AIProviderSummary) (bool, error) {
	userKey, err := p.userProviderKey(ctx, ownerID, provider.ID)
	if err != nil {
		return false, err
	}
	return UserProviderAvailability(provider, userKey != "", p.allowBYOK).Available, nil
}

func (p *Server) aiGatewayProviderAuthForUser(
	ctx context.Context,
	ownerID uuid.UUID,
	providerID uuid.UUID,
	clientProvider string,
) (aiGatewayProviderAuth, error) {
	apiKey, err := p.userProviderKey(ctx, ownerID, providerID)
	if err != nil || apiKey == "" {
		return aiGatewayProviderAuth{}, err
	}

	headers := map[string]string{}
	switch clientProvider {
	case fantasyanthropic.Name:
		headers["X-Api-Key"] = apiKey
	default:
		headers["Authorization"] = "Bearer " + apiKey
	}
	return aiGatewayProviderAuth{Headers: headers}, nil
}

func (p *Server) resolveAIGatewayRoute(
	ctx context.Context,
	ownerID uuid.UUID,
	provider database.AIProviderSummary,
	modelProviderHint string,
	model string,
) (aiGatewayModelRoute, error) {
	auth, err := p.aiGatewayProviderAuthForUser(
		ctx,
		ownerID,
		provider.ID,
		chatprovider.ClientProvider(provider.Type, model),
	)
	if err != nil {
		return aiGatewayModelRoute{}, xerrors.Errorf("resolve AI Gateway provider auth: %w", err)
	}
	return newAIGatewayModelRoute(provider, modelProviderHint, auth), nil
}

func (p *Server) resolveModelRouteForConfig(
	ctx context.Context,
	ownerID uuid.UUID,
	modelConfig database.ChatModelConfig,
) (aiGatewayModelRoute, error) {
	provider, err := p.gatewayProviderForConfig(ctx, modelConfig)
	if err != nil {
		return aiGatewayModelRoute{}, err
	}
	return p.resolveAIGatewayRoute(ctx, ownerID, provider, string(provider.Type), modelConfig.Model)
}

func (p *Server) gatewayProviderForConfig(
	ctx context.Context,
	modelConfig database.ChatModelConfig,
) (database.AIProviderSummary, error) {
	if !modelConfig.AIProviderID.Valid {
		return database.AIProviderSummary{}, xerrors.Errorf(
			"AI Gateway routing requires AI provider metadata for model config %s (%s)",
			modelConfig.ID,
			modelConfig.Model,
		)
	}
	//nolint:gocritic // Provider summaries hold no secret.
	provider, err := p.db.GetAIProviderSummaryByID(dbauthz.AsAIProviderMetadataReader(ctx), modelConfig.AIProviderID.UUID)
	if err != nil {
		return database.AIProviderSummary{}, xerrors.Errorf("get AI provider: %w", err)
	}
	if !provider.Enabled {
		return database.AIProviderSummary{}, xerrors.Errorf("AI provider %s is disabled", provider.ID)
	}
	return provider, nil
}
