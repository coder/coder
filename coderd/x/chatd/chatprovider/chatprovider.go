package chatprovider

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyazure "charm.land/fantasy/providers/azure"
	fantasybedrock "charm.land/fantasy/providers/bedrock"
	fantasygoogle "charm.land/fantasy/providers/google"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"
	fantasyopenrouter "charm.land/fantasy/providers/openrouter"
	fantasyvercel "charm.land/fantasy/providers/vercel"
	"github.com/google/uuid"
	"github.com/openai/openai-go/v3/option"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chatopenai"
	"github.com/coder/coder/v2/coderd/x/chatd/chatutil"
	"github.com/coder/coder/v2/coderd/x/chatfiles"
	"github.com/coder/coder/v2/codersdk"
)

var providerDisplayNameByName = map[string]string{
	fantasyanthropic.Name:    "Anthropic",
	fantasyazure.Name:        "Azure OpenAI",
	fantasybedrock.Name:      "AWS Bedrock",
	fantasygoogle.Name:       "Google",
	fantasyopenai.Name:       "OpenAI",
	fantasyopenaicompat.Name: "OpenAI Compatible",
	fantasyopenrouter.Name:   "OpenRouter",
	fantasyvercel.Name:       "Vercel AI Gateway",
	// Copilot is unsupported but still needs a display name for the
	// unsupported list and AI Settings.
	string(codersdk.AIProviderTypeCopilot): "GitHub Copilot",
}

// ProviderDisplayName returns a default display name for a provider.
func ProviderDisplayName(provider string) string {
	normalized := NormalizeProvider(provider)
	if normalized == "" {
		// Fall back for providers the harness cannot normalize, like copilot.
		normalized = strings.ToLower(strings.TrimSpace(provider))
	}
	if displayName, ok := providerDisplayNameByName[normalized]; ok {
		return displayName
	}
	return normalized
}

// AgentsSupportsProvider reports whether the Agents harness can use the
// provider type.
func AgentsSupportsProvider(provider string) bool {
	providerType := codersdk.AIProviderType(strings.ToLower(strings.TrimSpace(provider)))
	if codersdk.IsAgentsUnsupportedProviderType(providerType) {
		return false
	}
	return NormalizeProvider(provider) != ""
}

// UnsupportedProviders returns the configured providers the Agents harness
// cannot use, deduplicated by provider type.
func UnsupportedProviders(configured []ConfiguredProvider) []codersdk.ChatUnsupportedProvider {
	seen := make(map[string]struct{}, len(configured))
	unsupported := make([]codersdk.ChatUnsupportedProvider, 0)
	for _, provider := range configured {
		if AgentsSupportsProvider(provider.Provider) {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(provider.Provider))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unsupported = append(unsupported, codersdk.ChatUnsupportedProvider{
			Provider:    key,
			DisplayName: ProviderDisplayName(provider.Provider),
		})
	}
	slices.SortFunc(unsupported, func(a, b codersdk.ChatUnsupportedProvider) int {
		return strings.Compare(a.Provider, b.Provider)
	})
	return unsupported
}

// mediaRoute identifies a request path: the configured provider type, the
// fantasy client that carries its requests, and whether that client speaks
// the OpenAI Responses API.
type mediaRoute struct {
	provider  database.AIProviderType
	transport string
	responses bool
}

// routeMedia lists the media types a route accepts as file parts. The same
// rule applies to user attachments and to tool result media.
type routeMedia struct {
	// images lists the accepted raster image types. anyImage accepts all
	// raster image types.
	images   []string
	anyImage bool
	// imageCapBytes is the per-image inline limit. Zero means no limit.
	imageCapBytes int
	pdf           bool
	text          bool
	audio         bool
}

var (
	commonImageTypes = []string{"image/jpeg", "image/png", "image/gif", "image/webp"}
	googleImageTypes = []string{"image/jpeg", "image/png", "image/webp", "image/heic", "image/heif"}
	audioTypes       = []string{"audio/wav", "audio/mpeg", "audio/mp3"}
)

// mediaByRoute lists every route that chatd builds through aibridge. Other
// routes, such as fantasy clients that chatd never builds, accept no media.
var mediaByRoute = map[mediaRoute]routeMedia{
	{provider: database.AIProviderTypeAnthropic, transport: fantasyanthropic.Name}: {
		images: commonImageTypes, imageCapBytes: codersdk.AnthropicInlineImageCapBytes, pdf: true, text: true,
	},
	{provider: database.AIProviderTypeBedrock, transport: fantasyanthropic.Name}: {
		images: commonImageTypes, imageCapBytes: codersdk.AnthropicInlineImageCapBytes, pdf: true, text: true,
	},
	{provider: database.AIProviderTypeBedrock, transport: fantasyopenai.Name, responses: true}: {
		images: commonImageTypes, pdf: true,
	},
	// Bedrock uses Chat Completions only when a model config forces it.
	{provider: database.AIProviderTypeBedrock, transport: fantasyopenai.Name}: {
		images: commonImageTypes, pdf: true, audio: true,
	},
	{provider: database.AIProviderTypeOpenai, transport: fantasyopenai.Name, responses: true}: {
		images: commonImageTypes, pdf: true,
	},
	{provider: database.AIProviderTypeOpenai, transport: fantasyopenai.Name}: {
		images: commonImageTypes, pdf: true, audio: true,
	},
	// Azure Chat Completions rejects file content parts with HTTP 400, and
	// Gemini's OpenAI-compatible endpoint does not process them, so neither
	// route takes PDFs.
	{provider: database.AIProviderTypeAzure, transport: fantasyopenaicompat.Name}: {
		images: commonImageTypes, audio: true,
	},
	{provider: database.AIProviderTypeGoogle, transport: fantasyopenaicompat.Name}: {
		images: googleImageTypes, audio: true,
	},
	{provider: database.AIProviderTypeVercel, transport: fantasyopenaicompat.Name}: {
		anyImage: true, pdf: true, audio: true,
	},
	{provider: database.AIProviderTypeOpenrouter, transport: fantasyopenaicompat.Name}: {
		anyImage: true, pdf: true, audio: true,
	},
	{provider: database.AIProviderTypeOpenaiCompat, transport: fantasyopenaicompat.Name}: {
		anyImage: true, pdf: true, audio: true,
	},
}

func (r routeMedia) accepts(mediaType string) bool {
	baseType := chatfiles.BaseMediaType(mediaType)
	switch {
	// SVG is not a raster image. No route accepts it as a file part, so
	// user attachments inline it as text.
	case chatfiles.IsRasterImageMediaType(baseType):
		return r.anyImage || slices.Contains(r.images, baseType)
	case baseType == "application/pdf":
		return r.pdf
	case strings.HasPrefix(baseType, "text/"):
		return r.text
	default:
		return r.audio && slices.Contains(audioTypes, baseType)
	}
}

func (m Model) routeMedia() routeMedia {
	return mediaByRoute[mediaRoute{
		provider:  database.AIProviderType(m.RouteProvider()),
		transport: NormalizeProvider(m.Provider()),
		responses: m.transport.UsesResponses(),
	}]
}

// AcceptsFilePartMediaType reports whether m's route accepts mediaType as a
// file part, in a user message or in a tool result. Callers replace rejected
// parts with text, so a false negative costs fidelity while a false positive
// loses the part or fails the request. Unknown routes therefore accept
// nothing.
func (m Model) AcceptsFilePartMediaType(mediaType string) bool {
	return m.routeMedia().accepts(mediaType)
}

// InlineImageCapBytes returns the per-image byte cap of m's route, or
// (0, false) when no documented cap applies.
func (m Model) InlineImageCapBytes() (int, bool) {
	imageCap := m.routeMedia().imageCapBytes
	return imageCap, imageCap > 0
}

// ProviderAPIKeys contains API keys for provider calls.
type ProviderAPIKeys struct {
	OpenAI            string
	Anthropic         string
	ByProvider        map[string]string
	BaseURLByProvider map[string]string
}

// UserProviderKey is a user-supplied API key for a specific provider.
type UserProviderKey struct {
	ChatProviderID uuid.UUID
	APIKey         string
}

// ProviderAvailability describes whether a provider has a usable
// API key and, if not, why.
type ProviderAvailability struct {
	Available         bool
	UnavailableReason codersdk.ChatModelProviderUnavailableReason
}

// ConfiguredProvider is an enabled provider loaded from database config.
type ConfiguredProvider struct {
	ProviderID                 uuid.UUID
	Provider                   string
	APIKey                     string
	BaseURL                    string
	CentralAPIKeyEnabled       bool
	AllowUserAPIKey            bool
	AllowCentralAPIKeyFallback bool
	// SupportsAmbientCredentials reports that the provider configuration supports
	// ambient credentials. It does not verify that credentials are available.
	SupportsAmbientCredentials bool
}

// APIKey returns the effective API key for a provider.
func (k ProviderAPIKeys) APIKey(provider string) string {
	normalized := NormalizeProvider(provider)
	if normalized == "" {
		return ""
	}

	if k.ByProvider != nil {
		if key := strings.TrimSpace(k.ByProvider[normalized]); key != "" {
			return key
		}
	}

	switch normalized {
	case fantasyopenai.Name:
		return strings.TrimSpace(k.OpenAI)
	case fantasyanthropic.Name:
		return strings.TrimSpace(k.Anthropic)
	default:
		return ""
	}
}

// HasProvider reports whether a provider has an explicit resolved entry
// in the provider key map, even when the resolved key is empty.
func (k ProviderAPIKeys) HasProvider(provider string) bool {
	normalized := NormalizeProvider(provider)
	if normalized == "" || k.ByProvider == nil {
		return false
	}
	_, ok := k.ByProvider[normalized]
	return ok
}

// BaseURL returns the configured base URL for a provider.
func (k ProviderAPIKeys) BaseURL(provider string) string {
	normalized := NormalizeProvider(provider)
	if normalized == "" || k.BaseURLByProvider == nil {
		return ""
	}
	return strings.TrimSpace(k.BaseURLByProvider[normalized])
}

// mergedFromFallback keeps both maps non-nil so callers can add providers and
// mirrors legacy OpenAI/Anthropic keys into ByProvider for provider-name lookups.
func mergedFromFallback(fallback ProviderAPIKeys) ProviderAPIKeys {
	merged := ProviderAPIKeys{
		OpenAI:            strings.TrimSpace(fallback.OpenAI),
		Anthropic:         strings.TrimSpace(fallback.Anthropic),
		ByProvider:        map[string]string{},
		BaseURLByProvider: map[string]string{},
	}
	for provider, apiKey := range fallback.ByProvider {
		if normalized := NormalizeProvider(provider); normalized != "" {
			if key := strings.TrimSpace(apiKey); key != "" {
				merged.ByProvider[normalized] = key
			}
		}
	}
	for provider, baseURL := range fallback.BaseURLByProvider {
		if normalized := NormalizeProvider(provider); normalized != "" {
			if url := strings.TrimSpace(baseURL); url != "" {
				merged.BaseURLByProvider[normalized] = url
			}
		}
	}
	if merged.OpenAI != "" {
		merged.ByProvider[fantasyopenai.Name] = merged.OpenAI
	}
	if merged.Anthropic != "" {
		merged.ByProvider[fantasyanthropic.Name] = merged.Anthropic
	}
	return merged
}

// ResolveUserProviderKeys computes effective API keys and per-provider
// availability for a given user. It considers the provider's credential
// policy flags alongside central (DB/deployment) keys and the user's
// personal keys.
func ResolveUserProviderKeys(
	fallback ProviderAPIKeys,
	providers []ConfiguredProvider,
	userKeys []UserProviderKey,
) (ProviderAPIKeys, map[string]ProviderAvailability) {
	merged := mergedFromFallback(fallback)

	userKeyByProviderID := make(map[uuid.UUID]string, len(userKeys))
	for _, userKey := range userKeys {
		if userKey.ChatProviderID == uuid.Nil {
			continue
		}
		if key := strings.TrimSpace(userKey.APIKey); key != "" {
			userKeyByProviderID[userKey.ChatProviderID] = key
		}
	}

	availabilityByProvider := make(map[string]ProviderAvailability, len(providers))
	for _, provider := range providers {
		normalizedProvider := NormalizeProvider(provider.Provider)
		if normalizedProvider == "" {
			continue
		}

		if url := strings.TrimSpace(provider.BaseURL); url != "" {
			merged.BaseURLByProvider[normalizedProvider] = url
		}

		var userKey string
		if provider.ProviderID != uuid.Nil {
			userKey = userKeyByProviderID[provider.ProviderID]
		}

		var centralKey string
		if provider.CentralAPIKeyEnabled {
			if key := strings.TrimSpace(provider.APIKey); key != "" {
				centralKey = key
			} else {
				centralKey = fallback.APIKey(normalizedProvider)
			}
		}

		resolved := ProviderAvailability{}
		chosenKey := ""
		switch {
		case provider.AllowUserAPIKey && userKey != "":
			chosenKey = userKey
			resolved.Available = true
		case centralKey != "":
			if !provider.AllowUserAPIKey || provider.AllowCentralAPIKeyFallback {
				chosenKey = centralKey
				resolved.Available = true
			} else {
				resolved.UnavailableReason = codersdk.ChatModelProviderUnavailableReasonUserAPIKeyRequired
			}
		case (normalizedProvider == fantasybedrock.Name || provider.SupportsAmbientCredentials) && provider.CentralAPIKeyEnabled:
			// These provider configurations support ambient credentials without an
			// explicit key, but only when the credential policy allows central
			// credentials to satisfy the request.
			if !provider.AllowUserAPIKey || provider.AllowCentralAPIKeyFallback {
				resolved.Available = true
			} else {
				resolved.UnavailableReason = codersdk.ChatModelProviderUnavailableReasonUserAPIKeyRequired
			}
		case provider.AllowUserAPIKey && provider.AllowCentralAPIKeyFallback && provider.CentralAPIKeyEnabled:
			// When users can add their own key, a missing central fallback key is
			// still something the user can remedy.
			resolved.UnavailableReason = codersdk.ChatModelProviderUnavailableReasonUserAPIKeyRequired
		case provider.AllowUserAPIKey:
			resolved.UnavailableReason = codersdk.ChatModelProviderUnavailableReasonUserAPIKeyRequired
		default:
			resolved.UnavailableReason = codersdk.ChatModelProviderUnavailableMissingAPIKey
		}

		setResolvedProviderAPIKey(&merged, normalizedProvider, chosenKey, resolved)
		availabilityByProvider[normalizedProvider] = resolved
	}

	return merged, availabilityByProvider
}

// setResolvedProviderAPIKey keeps ByProvider presence aligned with
// resolved provider availability. An empty value means ambient
// credentials may satisfy the provider. An absent entry means the
// provider is not resolvable.
func setResolvedProviderAPIKey(keys *ProviderAPIKeys, provider string, apiKey string, availability ProviderAvailability) {
	normalizedProvider := NormalizeProvider(provider)
	if normalizedProvider == "" {
		return
	}
	if keys.ByProvider == nil {
		keys.ByProvider = map[string]string{}
	}

	delete(keys.ByProvider, normalizedProvider)
	trimmedKey := strings.TrimSpace(apiKey)
	switch normalizedProvider {
	case fantasyopenai.Name:
		keys.OpenAI = trimmedKey
	case fantasyanthropic.Name:
		keys.Anthropic = trimmedKey
	}
	if trimmedKey != "" || availability.Available {
		keys.ByProvider[normalizedProvider] = trimmedKey
	}
}

// NormalizeProvider canonicalizes a provider name.
func NormalizeProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case fantasyanthropic.Name:
		return fantasyanthropic.Name
	case fantasyazure.Name:
		return fantasyazure.Name
	case fantasybedrock.Name:
		return fantasybedrock.Name
	case fantasygoogle.Name:
		return fantasygoogle.Name
	case fantasyopenai.Name:
		return fantasyopenai.Name
	case fantasyopenaicompat.Name:
		return fantasyopenaicompat.Name
	case fantasyopenrouter.Name:
		return fantasyopenrouter.Name
	case fantasyvercel.Name:
		return fantasyvercel.Name
	default:
		return ""
	}
}

func ResolveModelWithProviderHint(modelName, providerHint string) (provider string, model string, err error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return "", "", xerrors.New("model is required")
	}

	// A valid provider hint is authoritative, so preserve the model ID
	// instead of interpreting its namespace as a different provider.
	if provider := NormalizeProvider(providerHint); provider != "" {
		return provider, modelName, nil
	}

	if provider, modelID, ok := parseCanonicalModelRef(modelName); ok {
		return provider, modelID, nil
	}

	normalized := strings.ToLower(modelName)
	switch normalized {
	case "claude-opus-4-6":
		return fantasyanthropic.Name, "claude-opus-4-6", nil
	case "gpt-5.2":
		return fantasyopenai.Name, "gpt-5.2", nil
	case "gemini-2.5-flash":
		return fantasygoogle.Name, "gemini-2.5-flash", nil
	}

	if isChatModelForProvider(fantasyanthropic.Name, normalized) {
		return fantasyanthropic.Name, modelName, nil
	}
	if isChatModelForProvider(fantasyopenai.Name, normalized) {
		return fantasyopenai.Name, modelName, nil
	}
	if isChatModelForProvider(fantasygoogle.Name, normalized) {
		return fantasygoogle.Name, modelName, nil
	}

	return "", "", xerrors.Errorf("unknown model %q", modelName)
}

func parseCanonicalModelRef(modelRef string) (provider string, model string, ok bool) {
	modelRef = strings.TrimSpace(modelRef)
	if modelRef == "" {
		return "", "", false
	}

	for _, separator := range []string{":", "/"} {
		before, after, found := strings.Cut(modelRef, separator)
		if !found {
			continue
		}

		provider := NormalizeProvider(before)
		modelID := strings.TrimSpace(after)
		if provider != "" && modelID != "" {
			return provider, modelID, true
		}
	}

	return "", "", false
}

// IsAnthropicFamilyModelID reports whether a model ID names a Claude
// model regardless of the transport it is served through: OpenRouter and
// Vercel namespaces ("anthropic/claude-haiku-4.5"), Bedrock IDs
// ("anthropic.claude-...", "us.anthropic.claude-..."), and bare Claude
// IDs on generic OpenAI-compatible gateways.
func IsAnthropicFamilyModelID(modelID string) bool {
	normalized := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasPrefix(normalized, "anthropic/") ||
		strings.HasPrefix(normalized, "anthropic.") ||
		strings.Contains(normalized, ".anthropic.") ||
		strings.Contains(normalized, "claude")
}

// bedrockIsAnthropicModel reports whether a model ID on a bedrock provider
// uses the Anthropic Messages wire shape. InvokeModel configurations can use a
// client-facing Claude alias while remapping it to an AWS model ID upstream.
func bedrockIsAnthropicModel(model string) bool {
	return strings.HasPrefix(model, "claude-") ||
		strings.HasPrefix(model, "anthropic.") ||
		strings.Contains(model, ".anthropic.") ||
		strings.Contains(model, "/anthropic.")
}

// ClientProvider returns the fantasy provider whose client chatd builds for a
// model on an AI provider of the given type. Bedrock serves Claude models in
// the Anthropic Messages format and other models through the OpenAI Responses
// API.
func ClientProvider(providerType database.AIProviderType, model string) string {
	switch providerType {
	case database.AIProviderTypeAnthropic:
		return fantasyanthropic.Name
	case database.AIProviderTypeBedrock:
		// Bedrock Mantle serves both Anthropic Messages and OpenAI Responses
		// shapes; the model ID vendor prefix picks the wire format.
		if bedrockIsAnthropicModel(model) {
			return fantasyanthropic.Name
		}
		return fantasyopenai.Name
	case database.AIProviderTypeOpenai:
		return fantasyopenai.Name
	default:
		return fantasyopenaicompat.Name
	}
}

// UsesOpenAIReasoningShape reports whether the client chatd builds for a model
// can apply OpenAI's reasoning-model request shape: the OpenAI client, and
// Azure OpenAI on the OpenAI-compatible client.
func UsesOpenAIReasoningShape(providerType database.AIProviderType, model string) bool {
	return providerType == database.AIProviderTypeAzure ||
		ClientProvider(providerType, model) == fantasyopenai.Name
}

// MoveReasoningModelOverride returns config with the deprecated
// openai_config.reasoning_model moved to capabilities.reasoning, which wins
// when both are set. The old field had no effect on a model that does not take
// OpenAI's reasoning-model request shape, so its value is dropped there.
func MoveReasoningModelOverride(
	config codersdk.ChatModelCallConfig,
	providerType database.AIProviderType,
	model string,
) codersdk.ChatModelCallConfig {
	if config.OpenAIConfig == nil || config.OpenAIConfig.ReasoningModel == nil {
		return config
	}
	if config.Capabilities.Reasoning == nil && UsesOpenAIReasoningShape(providerType, model) {
		config.Capabilities.Reasoning = config.OpenAIConfig.ReasoningModel
	}
	openAIConfig := *config.OpenAIConfig
	openAIConfig.ReasoningModel = nil
	config.OpenAIConfig = &openAIConfig
	if openAIConfig == (codersdk.ChatModelOpenAIConfig{}) {
		config.OpenAIConfig = nil
	}
	return config
}

// DropReasoningSettingsWhenOff returns config as a model call uses it. With
// capabilities.reasoning set to false, the reasoning settings stay stored but
// none of them reaches a request.
func DropReasoningSettingsWhenOff(config codersdk.ChatModelCallConfig) codersdk.ChatModelCallConfig {
	if reasoning := config.Capabilities.Reasoning; reasoning == nil || *reasoning {
		return config
	}
	config.ReasoningEffort = nil
	if config.ProviderOptions == nil {
		return config
	}
	options := *config.ProviderOptions
	if options.OpenAI != nil {
		openAI := *options.OpenAI
		openAI.ReasoningMode, openAI.ReasoningSummary = nil, nil
		options.OpenAI = &openAI
	}
	if options.Anthropic != nil {
		anthropic := *options.Anthropic
		anthropic.Thinking = nil
		options.Anthropic = &anthropic
	}
	if options.Google != nil {
		google := *options.Google
		google.ThinkingConfig = nil
		options.Google = &google
	}
	config.ProviderOptions = &options
	return config
}

// ComputerUseModelRequirement describes the models that ComputerUseProvider
// accepts.
const ComputerUseModelRequirement = "a model from an Anthropic or OpenAI AI provider, a Claude model from an AWS Bedrock AI provider, or a model from an OpenAI-compatible AI provider"

// ComputerUseProvider returns the computer use tool flavor for a model on an
// AI provider of the given type. The flavor follows the API format of the
// client that chatd builds for the model:
//   - Anthropic Messages gets the Anthropic tool, so a Claude model on AWS
//     Bedrock gets it too.
//   - OpenAI Responses gets the hosted OpenAI tool, but only on OpenAI: it is
//     untested on Bedrock Mantle.
//   - Chat completions has no hosted computer tool, so it gets the
//     openai-compat flavor, an ordinary function tool, but only on
//     OpenAI-compatible providers. The other provider types that use this
//     client stay unsupported until each is verified.
func ComputerUseProvider(providerType database.AIProviderType, model string) (codersdk.ChatComputerUseProvider, bool) {
	switch ClientProvider(providerType, model) {
	case fantasyanthropic.Name:
		return codersdk.ChatComputerUseProviderAnthropic, true
	case fantasyopenai.Name:
		if providerType == database.AIProviderTypeOpenai {
			return codersdk.ChatComputerUseProviderOpenAI, true
		}
	case fantasyopenaicompat.Name:
		if providerType == database.AIProviderTypeOpenaiCompat {
			return codersdk.ChatComputerUseProviderOpenAICompat, true
		}
	}
	return "", false
}

func isChatModelForProvider(provider, modelID string) bool {
	normalizedProvider := NormalizeProvider(provider)
	normalizedModel := strings.ToLower(strings.TrimSpace(modelID))
	switch normalizedProvider {
	case fantasyopenai.Name:
		return strings.HasPrefix(normalizedModel, "gpt-") ||
			strings.HasPrefix(normalizedModel, "chatgpt-") ||
			chatopenai.IsReasoningModel(normalizedModel)
	case fantasyanthropic.Name:
		return strings.HasPrefix(normalizedModel, "claude-")
	case fantasygoogle.Name:
		return strings.HasPrefix(normalizedModel, "gemini-") ||
			strings.HasPrefix(normalizedModel, "gemma-")
	default:
		return false
	}
}

// AnthropicThinkingDisplayFromChat normalizes chat-config thinking display
// values for Anthropic and returns the canonical provider display value.
func AnthropicThinkingDisplayFromChat(value *string) *fantasyanthropic.ThinkingDisplay {
	if value == nil {
		return nil
	}

	normalized := strings.ToLower(strings.TrimSpace(*value))
	if normalized == "" {
		return nil
	}

	display := chatutil.NormalizedEnumValue(
		normalized,
		string(fantasyanthropic.ThinkingDisplaySummarized),
		string(fantasyanthropic.ThinkingDisplayOmitted),
	)
	if display == nil {
		return nil
	}
	valueCopy := fantasyanthropic.ThinkingDisplay(*display)
	return &valueCopy
}

// GoogleThinkingLevelFromChat normalizes chat-config thinking level values
// for Google and returns the canonical provider level value.
func GoogleThinkingLevelFromChat(value *string) *fantasygoogle.ThinkingLevel {
	if value == nil {
		return nil
	}

	normalized := strings.ToLower(strings.TrimSpace(*value))
	if normalized == "" {
		return nil
	}

	return chatutil.NormalizedEnumValue(
		normalized,
		fantasygoogle.ThinkingLevelMinimal,
		fantasygoogle.ThinkingLevelLow,
		fantasygoogle.ThinkingLevelMedium,
		fantasygoogle.ThinkingLevelHigh,
	)
}

// Header constants sent on upstream LLM API requests so that
// intermediaries (e.g. aibridged) can correlate traffic back to
// Coder entities.
const (
	// HeaderCoderOwnerID identifies the Coder user who owns the chat.
	HeaderCoderOwnerID = "X-Coder-Owner-Id"
	// HeaderCoderChatID identifies the top-level (parent) chat.
	// For root chats this is the chat's own ID; for subchats it
	// is the parent chat's ID.
	HeaderCoderChatID = "X-Coder-Chat-Id"
	// HeaderCoderSubchatID identifies the current subchat. Only
	// present when the request originates from a child chat.
	HeaderCoderSubchatID = "X-Coder-Subchat-Id"
	// HeaderCoderWorkspaceID identifies the workspace associated
	// with the chat, if any.
	HeaderCoderWorkspaceID = "X-Coder-Workspace-Id"
)

// CoderHeaders builds the set of Coder identity headers to attach
// to outgoing LLM API requests for the given chat.
func CoderHeaders(chat database.Chat) map[string]string {
	chatID := chat.ID
	if chat.ParentChatID.Valid {
		chatID = chat.ParentChatID.UUID
	}
	h := map[string]string{
		HeaderCoderOwnerID: chat.OwnerID.String(),
		HeaderCoderChatID:  chatID.String(),
	}
	if chat.ParentChatID.Valid {
		h[HeaderCoderSubchatID] = chat.ID.String()
	}
	if chat.WorkspaceID.Valid {
		h[HeaderCoderWorkspaceID] = chat.WorkspaceID.UUID.String()
	}
	return h
}

// AnthropicBetaContext1M is the beta token for Anthropic's 1M context window.
const AnthropicBetaContext1M = "context-1m-2025-08-07"

// HeaderAnthropicBeta names Anthropic's beta feature header.
const HeaderAnthropicBeta = "Anthropic-Beta"

// BetaHeadersFromCallConfig returns beta feature headers for Anthropic calls.
func BetaHeadersFromCallConfig(providerName string, config *codersdk.ChatModelCallConfig) map[string]string {
	if config == nil || config.ProviderOptions == nil || config.ProviderOptions.Anthropic == nil {
		return nil
	}
	enabled := config.ProviderOptions.Anthropic.Context1MEnabled
	if enabled == nil || !*enabled {
		return nil
	}
	if NormalizeProvider(providerName) != fantasyanthropic.Name {
		return nil
	}
	return map[string]string{HeaderAnthropicBeta: AnthropicBetaContext1M}
}

// openAIResponsesAPIOverride returns the configured OpenAI Responses API
// override, or nil when the model config leaves the choice to the provider
// SDK's known-model list. It stays unexported so the decision is reachable
// only from client construction.
func openAIResponsesAPIOverride(config *codersdk.ChatModelOpenAIConfig) *bool {
	if config == nil {
		return nil
	}
	return config.UseResponsesAPI
}

// effectiveOpenAIConfig fills the Responses API and reasoning-model overrides
// a configured reasoning mode implies when the config leaves them unset,
// because the SDK's known-model list cannot vouch for an alias it has never seen.
func effectiveOpenAIConfig(callConfig *codersdk.ChatModelCallConfig) (openAIConfig *codersdk.ChatModelOpenAIConfig, reasoning *bool) {
	if callConfig == nil {
		return nil, nil
	}
	reasoning = callConfig.Capabilities.Reasoning
	if chatopenai.ReasoningMode(callConfig) == nil {
		return callConfig.OpenAIConfig, reasoning
	}
	var config codersdk.ChatModelOpenAIConfig
	if callConfig.OpenAIConfig != nil {
		config = *callConfig.OpenAIConfig
	}
	if config.UseResponsesAPI == nil {
		config.UseResponsesAPI = ptr.Ref(true)
	}
	if reasoning == nil {
		reasoning = ptr.Ref(true)
	}
	return &config, reasoning
}

// ModelFromConfig resolves a provider/model pair and constructs a fantasy
// language model client using the provided provider credentials. The
// userAgent is sent as the User-Agent header on every outgoing LLM
// API request. extraHeaders, when non-nil, are sent as additional
// HTTP headers on every request. httpClient, when non-nil, is used for
// all provider HTTP requests. callConfig carries the model's client-scoped
// settings applied here: the transport override, the reasoning mode, and the
// reasoning override.
func ModelFromConfig(
	providerHint string,
	modelName string,
	providerKeys ProviderAPIKeys,
	userAgent string,
	extraHeaders map[string]string,
	httpClient *http.Client,
	callConfig *codersdk.ChatModelCallConfig,
) (Model, error) {
	provider, modelID, err := ResolveModelWithProviderHint(modelName, providerHint)
	if err != nil {
		return Model{}, err
	}

	if err := chatopenai.ValidateReasoningMode(provider, callConfig); err != nil {
		return Model{}, err
	}
	openAIConfig, reasoning := effectiveOpenAIConfig(callConfig)

	apiKey := providerKeys.APIKey(provider)
	if apiKey == "" {
		return Model{}, missingProviderAPIKeyError(provider)
	}
	baseURL := providerKeys.BaseURL(provider)

	var providerClient fantasy.Provider
	switch provider {
	case fantasyanthropic.Name:
		options := []fantasyanthropic.Option{
			fantasyanthropic.WithAPIKey(apiKey),
			fantasyanthropic.WithUserAgent(userAgent),
		}
		if len(extraHeaders) > 0 {
			options = append(options, fantasyanthropic.WithHeaders(extraHeaders))
		}
		if baseURL != "" {
			options = append(options, fantasyanthropic.WithBaseURL(baseURL))
		}
		if httpClient != nil {
			options = append(options, fantasyanthropic.WithHTTPClient(httpClient))
		}
		providerClient, err = fantasyanthropic.New(options...)
	case fantasyopenai.Name:
		// Resolved once here so a later mutation of the config cannot move
		// the client off the transport NewModel records.
		useResponses := chatopenai.UsesResponsesAPI(modelID, openAIResponsesAPIOverride(openAIConfig))
		options := []fantasyopenai.Option{
			fantasyopenai.WithAPIKey(apiKey),
			fantasyopenai.WithUseResponsesAPI(),
			fantasyopenai.WithResponsesAPIFunc(func(string) bool { return useResponses }),
			fantasyopenai.WithUserAgent(userAgent),
		}
		if len(extraHeaders) > 0 {
			options = append(options, fantasyopenai.WithHeaders(extraHeaders))
		}
		if baseURL != "" {
			options = append(options, fantasyopenai.WithBaseURL(baseURL))
		}
		if httpClient != nil {
			options = append(options, fantasyopenai.WithHTTPClient(httpClient))
		}
		if reasoning != nil {
			reasoningModel := *reasoning
			options = append(options, fantasyopenai.WithReasoningModelFunc(func(string) bool { return reasoningModel }))
		}
		// The pinned SDK reinterprets pre-serialization overlay keys as JSON paths.
		// Escape the dot so its merge adds mode without replacing reasoning.
		if mode := chatopenai.ReasoningMode(callConfig); mode != nil {
			options = append(options, fantasyopenai.WithSDKOptions(option.WithJSONSet(`reasoning\.mode`, *mode)))
		}
		providerClient, err = fantasyopenai.New(options...)
	case fantasyopenaicompat.Name:
		httpClient = withOpenAICompatRequestPatches(httpClient)
		options := []fantasyopenaicompat.Option{
			fantasyopenaicompat.WithAPIKey(apiKey),
			fantasyopenaicompat.WithUserAgent(userAgent),
		}
		if len(extraHeaders) > 0 {
			options = append(options, fantasyopenaicompat.WithHeaders(extraHeaders))
		}
		if baseURL != "" {
			options = append(options, fantasyopenaicompat.WithBaseURL(baseURL))
		}
		if httpClient != nil {
			options = append(options, fantasyopenaicompat.WithHTTPClient(httpClient))
		}
		if reasoning != nil {
			reasoningModel := *reasoning
			options = append(options, fantasyopenaicompat.WithLanguageModelOptions(
				fantasyopenai.WithLanguageModelReasoningModelFunc(func(string) bool { return reasoningModel }),
			))
		}
		providerClient, err = fantasyopenaicompat.New(options...)
	default:
		return Model{}, xerrors.Errorf("unsupported model provider %q", provider)
	}
	if err != nil {
		return Model{}, xerrors.Errorf("create %s provider: %w", provider, err)
	}

	model, err := providerClient.LanguageModel(context.Background(), modelID)
	if err != nil {
		return Model{}, xerrors.Errorf("load %s model: %w", provider, err)
	}
	return NewModel(model, openAIConfig), nil
}

func missingProviderAPIKeyError(provider string) error {
	switch provider {
	case fantasyanthropic.Name:
		return xerrors.New("ANTHROPIC_API_KEY is not set")
	case fantasyopenai.Name:
		return xerrors.New("OPENAI_API_KEY is not set")
	case fantasyopenaicompat.Name:
		return xerrors.New("OPENAI_COMPAT_API_KEY is not set")
	default:
		return xerrors.Errorf("API key for provider %q is not set", provider)
	}
}

// ProviderOptionsForCall builds the provider options for one inference call.
// Config conversion and reasoning effort both create OpenAI option structs, so
// owning them together is what keeps their type aligned with the model's
// transport. requestedEffort is the caller's per-turn choice, which moves to
// the nearest level the model's reasoning effort setting allows.
func ProviderOptionsForCall(
	model Model,
	config codersdk.ChatModelCallConfig,
	requestedEffort *string,
) fantasy.ProviderOptions {
	options := providerOptionsFromChatModelConfig(model, config.ProviderOptions)
	if !model.Valid() {
		return options
	}
	efforts := reasoningEfforts(NormalizeProvider(model.Provider()), model.ModelID(), config)
	effort := efforts.Resolve(requestedEffort)
	options = applyReasoningEffort(model, options, effort)
	options = applyGoogleCompatThinkingConfig(model, options, config, effort)
	return ensureOpenAIResponsesIncludes(model, options)
}

// ensureOpenAIResponsesIncludes requests encrypted reasoning on every
// Responses call, so reasoning can be replayed without provider-side storage.
// An options block created here leaves Store unset, keeping the provider's
// default.
func ensureOpenAIResponsesIncludes(
	model Model,
	options fantasy.ProviderOptions,
) fantasy.ProviderOptions {
	if !model.transport.UsesResponses() {
		return options
	}
	if options == nil {
		options = fantasy.ProviderOptions{}
	}
	responsesOptions := ensureProviderOptions[fantasyopenai.ResponsesProviderOptions](options, fantasyopenai.Name)
	responsesOptions.Include = chatopenai.EnsureResponseIncludes(responsesOptions.Include)
	return options
}

func providerOptionsFromChatModelConfig(
	model Model,
	options *codersdk.ChatModelProviderOptions,
) fantasy.ProviderOptions {
	if options == nil {
		return nil
	}

	result := fantasy.ProviderOptions{}

	if options.OpenAI != nil {
		result[fantasyopenai.Name] = chatopenai.ProviderOptionsFromChatConfig(
			model.transport,
			options.OpenAI,
		)
	}
	if options.Anthropic != nil {
		result[fantasyanthropic.Name] = anthropicProviderOptionsFromChatConfig(
			options.Anthropic,
		)
	}
	if options.OpenAICompat != nil {
		result[fantasyopenaicompat.Name] = openAICompatProviderOptionsFromChatConfig(
			options.OpenAICompat,
		)
	}

	if len(result) == 0 {
		return nil
	}
	return result
}

func anthropicProviderOptionsFromChatConfig(
	options *codersdk.ChatModelAnthropicProviderOptions,
) *fantasyanthropic.ProviderOptions {
	result := &fantasyanthropic.ProviderOptions{
		SendReasoning:          options.SendReasoning,
		ThinkingDisplay:        AnthropicThinkingDisplayFromChat(options.ThinkingDisplay),
		DisableParallelToolUse: options.DisableParallelToolUse,
	}
	if options.Thinking != nil && options.Thinking.BudgetTokens != nil {
		result.Thinking = &fantasyanthropic.ThinkingProviderOption{
			BudgetTokens: *options.Thinking.BudgetTokens,
		}
	}
	return result
}

func openAICompatProviderOptionsFromChatConfig(
	options *codersdk.ChatModelOpenAICompatProviderOptions,
) *fantasyopenaicompat.ProviderOptions {
	return &fantasyopenaicompat.ProviderOptions{
		User: chatutil.NormalizedStringPointer(options.User),
	}
}
