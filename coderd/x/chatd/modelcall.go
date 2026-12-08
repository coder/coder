package chatd

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/codersdk"
)

const defaultChatMaxOutputTokens = int64(32_000)

// FastModePriceAvailable checks the complete Fast bundle for the exact model
// sent to the selected provider, without falling back to a reported alias.
// The caller must have already authorized access to the model configuration.
func FastModePriceAvailable(ctx context.Context, store database.Store, organizationID uuid.UUID, provider database.AIProvider, model string) (bool, error) {
	//nolint:gocritic // Model access is checked before the restricted price lookup.
	_, err := store.GetAIModelPriceForProvider(dbauthz.AsSystemRestricted(ctx), database.GetAIModelPriceForProviderParams{
		ProviderType:   string(provider.Type),
		ProviderID:     provider.ID,
		OrganizationID: uuid.NullUUID{UUID: organizationID, Valid: true},
		Model:          model,
		ProviderModel:  model,
		ServiceTier:    "fast",
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, xerrors.Errorf("get Fast price for model %q: %w", model, err)
	}
	return true, nil
}

func fastServiceTier(tier string) bool {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "fast", "priority":
		return true
	default:
		return false
	}
}

func configuredFastServiceTier(options fantasy.ProviderOptions) bool {
	switch openAI := options[fantasyopenai.Name].(type) {
	case *fantasyopenai.ProviderOptions:
		return openAI.ServiceTier != nil && fastServiceTier(*openAI.ServiceTier)
	case *fantasyopenai.ResponsesProviderOptions:
		return openAI.ServiceTier != nil && fastServiceTier(string(*openAI.ServiceTier))
	default:
		return false
	}
}

type modelCallSpec struct {
	// purpose labels resolver logs only; it does not affect call behavior.
	purpose        string
	chat           database.Chat
	explicitConfig *database.ChatModelConfig
	// requestedEffort overrides the config's default reasoning effort,
	// clamped to the config's max.
	requestedEffort *string
	// requestedFastMode applies only to the main user turn.
	requestedFastMode bool
	// maxOutputTokens overrides the config's output-token cap and the
	// package default.
	maxOutputTokens *int64
	// chatdScopedRoute resolves the route with chatd scope. Deployment-wide
	// override models must route for user-owned chats regardless of the
	// caller's actor.
	chatdScopedRoute bool
	// requireOpenAIResponses forces the Responses API when the route uses an
	// OpenAI client, and fails if the config explicitly disables it.
	requireOpenAIResponses bool
	buildOptions           modelBuildOptions
}

func chatRequestedEffort(chat database.Chat) *string {
	if !chat.LastReasoningEffort.Valid {
		return nil
	}
	return new(string(chat.LastReasoningEffort.ChatReasoningEffort))
}

// modelCallConfigParseError lets the advisor distinguish malformed options
// from route and client failures when deciding whether to fall back.
type modelCallConfigParseError struct{ err error }

func (e modelCallConfigParseError) Error() string {
	return "parse model call config: " + e.err.Error()
}

func (e modelCallConfigParseError) Unwrap() error { return e.err }

type resolvedModelCall struct {
	model                     chatprovider.Model
	dbConfig                  database.ChatModelConfig
	callConfig                codersdk.ChatModelCallConfig
	providerOptions           fantasy.ProviderOptions
	compactionProviderOptions fantasy.ProviderOptions
	resolvedProvider          string
	resolvedModel             string
	resolvedEffort            string
	route                     aiGatewayModelRoute
	debugEnabled              bool
	// reasoningRejected reports whether the provider rejected encrypted
	// reasoning replayed into a call to model.
	reasoningRejected *atomic.Bool
}

// stageModel uses the configured provider type rather than
// resolvedProvider, which is inferred from the model name for types such
// as copilot.
func (r resolvedModelCall) stageModel() chatloop.StageModel {
	stageModel := chatloop.StageModel{
		ProviderType: string(r.route.Provider.Type),
		Model:        r.resolvedModel,
		Effort:       r.resolvedEffort,
	}
	if r.model.Valid() {
		stageModel.Provider = r.model.Provider()
	}
	// Settings were validated when the provider was configured.
	if settings, err := db2sdk.AIProviderSettings(r.route.Provider.Settings); err == nil {
		stageModel.Bedrock = settings.Bedrock != nil
	}
	return stageModel
}

// resolveModelCall is the single pipeline from a spec to a ready model
// client plus the call metadata flows need.
func (p *Server) resolveModelCall(ctx context.Context, spec modelCallSpec) (resolvedModelCall, error) {
	out := resolvedModelCall{}

	var modelName string
	var configOptions []byte
	switch {
	case spec.explicitConfig != nil:
		out.dbConfig = *spec.explicitConfig
		modelName = out.dbConfig.Model
		configOptions = out.dbConfig.Options
	default:
		dbConfig, err := p.resolveModelConfig(ctx, spec.chat)
		if err != nil {
			return resolvedModelCall{}, xerrors.Errorf("resolve model config: %w", err)
		}
		if !dbConfig.Enabled {
			return resolvedModelCall{}, xerrors.Errorf("chat model config %s is disabled", dbConfig.ID)
		}
		out.dbConfig = dbConfig
		modelName = dbConfig.Model
		configOptions = dbConfig.Options
	}

	// clientCallConfig drives client construction; out.callConfig drives
	// per-call option derivation.
	clientCallConfig, err := parseModelConfigOptions(configOptions)
	if err != nil {
		return resolvedModelCall{}, modelCallConfigParseError{err: err}
	}
	out.callConfig = clientCallConfig
	switch {
	case spec.maxOutputTokens != nil:
		out.callConfig.MaxOutputTokens = spec.maxOutputTokens
	case out.callConfig.MaxOutputTokens == nil:
		out.callConfig.MaxOutputTokens = ptr.Ref(defaultChatMaxOutputTokens)
	}

	routeCtx := ctx
	if spec.chatdScopedRoute {
		//nolint:gocritic // Deployment-wide override models need chatd-scoped provider reads for user-owned chats.
		routeCtx = dbauthz.AsChatd(ctx)
	}
	out.route, err = p.resolveModelRouteForConfig(routeCtx, spec.chat.OwnerID, out.dbConfig)
	if err != nil {
		return resolvedModelCall{}, err
	}
	if spec.requireOpenAIResponses &&
		chatprovider.NormalizeProvider(string(out.route.Provider.Type)) == fantasyopenai.Name {
		clientCallConfig.OpenAIConfig, err = requireResponsesAPI(clientCallConfig.OpenAIConfig, modelName)
		if err != nil {
			return resolvedModelCall{}, err
		}
		out.callConfig.OpenAIConfig = clientCallConfig.OpenAIConfig
	}

	// The resolved identity feeds metadata, logs, and debug labels. The
	// client is constructed with the configured model string so gateway
	// validation sees the name exactly as configured.
	out.resolvedProvider, out.resolvedModel, err = chatprovider.ResolveModelWithProviderHint(
		modelName,
		out.route.ModelProviderHint,
	)
	if err != nil {
		return resolvedModelCall{}, xerrors.Errorf("resolve model metadata: %w", err)
	}

	requestFastMode := spec.requestedFastMode && out.route.Provider.Type == database.AIProviderTypeOpenai &&
		out.callConfig.AllowFastMode != nil && *out.callConfig.AllowFastMode

	debugSvc := p.debugService()
	out.debugEnabled = debugSvc != nil && debugSvc.IsEnabled(ctx, spec.chat.ID, spec.chat.OwnerID)

	// Coder-scale effort, before provider mapping can change or drop it.
	if effectiveEffort := chatprovider.ResolveReasoningEffort(spec.requestedEffort, out.callConfig.ReasoningEffort); effectiveEffort != nil {
		out.resolvedEffort = *effectiveEffort
	}

	buildOpts := spec.buildOptions
	buildOpts.RecordHTTP = out.debugEnabled
	buildOpts.StageModel = out.stageModel()
	model, err := p.newModel(ctx, modelClientRequest{
		Chat:         spec.chat,
		ModelName:    modelName,
		UserAgent:    chatprovider.UserAgent(),
		ExtraHeaders: chatprovider.CoderHeaders(spec.chat),
		CallConfig:   clientCallConfig,
	}, out.route, buildOpts)
	if err != nil {
		return resolvedModelCall{}, xerrors.Errorf("create model: %w", err)
	}
	// Innermost, so each provider attempt of a fallback records its own span.
	tracedModel := buildOpts.StageModel
	tracedModel.Provider = model.Provider()
	model = model.WithLanguageModel(p.stages.TraceModelCalls(model.LanguageModel(), chatloop.TracedModelOptions{
		StageModel: tracedModel,
		Identity:   chatIdentity(spec.chat),
		// chatd builds every client with its default object mode, and only
		// the native OpenAI client's default sends a JSON schema; the
		// others force a tool call.
		JSONObjects: model.Provider() == fantasyopenai.Name,
	}))
	model = p.withThinkingDropBlock(model, out.route.Provider.ID, clientCallConfig, spec.chat.ID)
	model = p.withQuickgenParamFallback(model, out.route.Provider.ID)
	out.reasoningRejected = &atomic.Bool{}
	model = p.withEncryptedReasoningFallback(model, spec.chat.ID, out.reasoningRejected)

	if out.debugEnabled {
		model = model.WithLanguageModel(chatdebug.WrapModel(model.LanguageModel(), debugSvc, chatdebug.RecorderOptions{
			ChatID:  spec.chat.ID,
			OwnerID: spec.chat.OwnerID,
		}))
	}
	out.model = model

	// Only the derived provider options see the coerced config; callConfig
	// stays as configured. This copy also prevents a per-turn priority request
	// from changing the shared model configuration.
	callOptions := coerceBedrockReasoningSummary(out.route.Provider.Type, modelName, out.callConfig)
	out.providerOptions = chatprovider.ProviderOptionsForCall(out.model, callOptions, spec.requestedEffort)
	out.compactionProviderOptions = out.providerOptions
	if requestFastMode {
		providers := codersdk.ChatModelProviderOptions{}
		if callOptions.ProviderOptions != nil {
			providers = *callOptions.ProviderOptions
		}
		openai := codersdk.ChatModelOpenAIProviderOptions{}
		if providers.OpenAI != nil {
			openai = *providers.OpenAI
		}
		openai.ServiceTier = ptr.Ref("priority")
		providers.OpenAI = &openai
		callOptions.ProviderOptions = &providers
		out.providerOptions = chatprovider.ProviderOptionsForCall(out.model, callOptions, spec.requestedEffort)
	}
	// Configured priority also applies to background calls. Check the effective
	// outgoing tier, not just whether the user requested Fast mode.
	if out.route.Provider.Type == database.AIProviderTypeOpenai && configuredFastServiceTier(out.providerOptions) {
		priced, err := FastModePriceAvailable(ctx, p.db, spec.chat.OrganizationID, out.route.Provider, out.resolvedModel)
		if err != nil {
			return resolvedModelCall{}, xerrors.Errorf("validate Fast model price: %w", err)
		}
		if !priced {
			return resolvedModelCall{}, chaterror.WithClassification(
				xerrors.Errorf("Fast pricing is not configured for model %q", out.resolvedModel),
				chaterror.ClassifiedError{
					Message:   "Fast mode is unavailable for this model.",
					Kind:      codersdk.ChatErrorKindConfig,
					Retryable: false,
					Detail:    "Ask an administrator to configure complete Fast pricing for this model and provider.",
				},
			)
		}
	}

	p.logger.Debug(ctx, "resolved model call",
		slog.F("purpose", spec.purpose),
		slog.F("chat_id", spec.chat.ID),
		slog.F("provider", out.resolvedProvider),
		slog.F("model", out.resolvedModel),
		slog.F("reasoning_effort", out.resolvedEffort),
		slog.F("debug_enabled", out.debugEnabled),
	)
	return out, nil
}

// requireResponsesAPI returns an OpenAI config that selects the Responses API.
// It never mutates config.
func requireResponsesAPI(
	config *codersdk.ChatModelOpenAIConfig,
	modelName string,
) (*codersdk.ChatModelOpenAIConfig, error) {
	var out codersdk.ChatModelOpenAIConfig
	if config != nil {
		if config.UseResponsesAPI != nil && !*config.UseResponsesAPI {
			return nil, chaterror.WithClassification(
				xerrors.Errorf("model %q disables the OpenAI Responses API, which computer use requires", modelName),
				chaterror.ClassifiedError{
					Kind:      codersdk.ChatErrorKindConfig,
					Retryable: false,
					Detail:    "Ask an administrator to enable the Responses API for this model or choose another computer use model.",
				},
			)
		}
		out = *config
	}
	out.UseResponsesAPI = ptr.Ref(true)
	return &out, nil
}

func (r resolvedModelCall) newCall() fantasy.Call {
	return fantasy.Call{
		ProviderOptions:  r.providerOptions,
		MaxOutputTokens:  r.callConfig.MaxOutputTokens,
		Temperature:      r.callConfig.Temperature,
		TopP:             r.callConfig.TopP,
		TopK:             r.callConfig.TopK,
		PresencePenalty:  r.callConfig.PresencePenalty,
		FrequencyPenalty: r.callConfig.FrequencyPenalty,
	}
}

// compactionSummaryCall follows the resolved call template, except summaries
// must not call tools. Streaming avoids the Anthropic SDK's non-streaming
// duration limit, while the explicit cap prevents adaptive thinking from
// exhausting fantasy's smaller provider default before producing summary text.
// The cap is not raised: the configured cap is the provider ceiling chatd
// knows, and providers reject a larger one. GenerateCompaction can only
// lower it, to the remaining context window.
func compactionSummaryCall(resolved resolvedModelCall) fantasy.Call {
	call := resolved.newCall()
	call.ProviderOptions = resolved.compactionProviderOptions
	toolChoiceNone := fantasy.ToolChoiceNone
	call.ToolChoice = &toolChoiceNone
	return call
}

func (r resolvedModelCall) newObjectCall(schemaName, schemaDescription string, maxOutputTokens int64) fantasy.ObjectCall {
	return fantasy.ObjectCall{
		SchemaName:        schemaName,
		SchemaDescription: schemaDescription,
		MaxOutputTokens:   ptr.Ref(maxOutputTokens),
		Temperature:       r.callConfig.Temperature,
		TopP:              r.callConfig.TopP,
		TopK:              r.callConfig.TopK,
		PresencePenalty:   r.callConfig.PresencePenalty,
		FrequencyPenalty:  r.callConfig.FrequencyPenalty,
		ProviderOptions:   r.providerOptions,
	}
}
