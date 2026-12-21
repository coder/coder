import type {
	AIModelPrice,
	ChatModel,
	ChatModelOverridesResponse,
	ChatModelProviderDescriptor,
	ChatPersonalModelOverride,
	ChatProviderConfig,
	OrganizationChatModelsResponse,
	UserChatPersonalModelOverridesResponse,
} from "#/api/typesGenerated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { MOCK_TIMESTAMP, MockChat } from "./chatEntities";
import { MockDefaultOrganization } from "./entities";

export const MockChatModel: ChatModel = {
	organization_id: "00000000-0000-0000-0000-000000000000",
	id: "model-1",
	ai_provider_id: "provider-1",
	model: "gpt-5",
	display_name: "gpt-5",
	enabled: true,
	is_default: false,
	context_limit: 200000,
	compression_threshold: 70,
	created_at: MOCK_TIMESTAMP,
	updated_at: MOCK_TIMESTAMP,
};

export const MockCompactionChatModel: ChatModel = {
	...MockChatModel,
	id: "compaction-model",
	model: "compact-mini",
	display_name: "Compact Mini",
	context_limit: 20_000,
	compression_threshold: 50,
};

/** Default organization for the shared chat models. */
export const MockCompactionOrganization = {
	...MockDefaultOrganization,
	id: MockChatModel.organization_id,
	name: "coder",
	display_name: "Coder",
	icon: "",
};

/** Organization override pointing at the shared compaction model. */
export const MockCompactionOverrides: ChatModelOverridesResponse = {
	overrides: [
		{ context: "compaction", model_config_id: MockCompactionChatModel.id },
	],
};

export const MockComputerUseChatModel: ChatModel = {
	...MockChatModel,
	id: "model-opus-5",
	ai_provider_id: "provider-anthropic",
	model: "claude-opus-5",
	display_name: "Claude Opus 5",
	computer_use_provider: "anthropic",
};

export const MockDefaultChatModel: ChatModel = {
	...MockChatModel,
	id: "model-config-1",
	organization_id: MockDefaultOrganization.id,
	is_default: true,
};

export const MockPersonalDefaultChatModel: ChatModel = {
	...MockChatModel,
	id: "model-gpt-4.1-mini",
	model: "gpt-4.1-mini",
	display_name: "GPT 4.1 Mini",
	context_limit: 1_000_000,
	is_default: true,
};

export const MockPersonalClaudeChatModel: ChatModel = {
	...MockPersonalDefaultChatModel,
	id: "model-claude-sonnet-4",
	ai_provider_id: "provider-anthropic",
	model: "claude-sonnet-4",
	display_name: "Claude Sonnet 4",
	context_limit: 200_000,
	is_default: false,
};

export const MockPersonalReasoningChatModel: ChatModel = {
	...MockPersonalDefaultChatModel,
	id: "model-gpt-5",
	model: "gpt-5",
	display_name: "GPT-5",
	is_default: false,
	model_config: {
		reasoning_effort: { default: "medium", max: "high" },
	},
	reasoning_efforts: ["none", "minimal", "low", "medium", "high"],
	default_reasoning_effort: "medium",
};

export const MockPersonalModelOptions: ModelSelectorOption[] = [
	{
		id: MockPersonalDefaultChatModel.id,
		provider: "openai",
		model: MockPersonalDefaultChatModel.model,
		displayName: MockPersonalDefaultChatModel.display_name,
		contextLimit: MockPersonalDefaultChatModel.context_limit,
	},
	{
		id: MockPersonalClaudeChatModel.id,
		provider: "anthropic",
		model: MockPersonalClaudeChatModel.model,
		displayName: MockPersonalClaudeChatModel.display_name,
		contextLimit: MockPersonalClaudeChatModel.context_limit,
	},
	{
		id: MockPersonalReasoningChatModel.id,
		provider: "openai",
		model: MockPersonalReasoningChatModel.model,
		displayName: MockPersonalReasoningChatModel.display_name,
		contextLimit: MockPersonalReasoningChatModel.context_limit,
		reasoningEffortDefault: "medium",
		reasoningEfforts: ["none", "minimal", "low", "medium", "high"],
	},
];

export const MockChatProviderConfig: ChatProviderConfig = {
	id: "provider-1",
	provider: "openai",
	display_name: "OpenAI",
	icon: "",
	enabled: true,
	has_api_key: true,
	central_api_key_enabled: true,
	allow_user_api_key: false,
	allow_central_api_key_fallback: true,
	base_url: "",
	source: "database",
	created_at: MOCK_TIMESTAMP,
	updated_at: MOCK_TIMESTAMP,
};

export const MockChatModelProviderDescriptor: ChatModelProviderDescriptor = {
	id: "provider-1",
	type: "openai",
	display_name: "OpenAI",
	icon: "",
	enabled: true,
	has_api_key: true,
	has_user_api_key: false,
	has_effective_api_key: true,
	allow_user_api_key: false,
	available: true,
};

/** The default chat model supports changing reasoning effort during an edit. */
export const MockChatReasoningModelCatalog: OrganizationChatModelsResponse = {
	models: [
		{
			...MockChatModel,
			id: MockChat.last_model_config_id,
			organization_id: MockChat.organization_id,
			model: "gpt-4o",
			display_name: "GPT-4o",
			is_default: true,
			model_config: {
				reasoning_effort: { default: "medium", max: "high" },
			},
			reasoning_efforts: ["low", "medium", "high"],
			default_reasoning_effort: "medium",
			created_at: "2026-02-18T00:00:00.000Z",
			updated_at: "2026-02-18T00:00:00.000Z",
		},
	],
	providers: [MockChatModelProviderDescriptor],
	unsupported_providers: [],
};

/** A stale model must fall back to the enabled model, not the disabled default. */
export const MockChatRecoveryModelCatalog: OrganizationChatModelsResponse = {
	...MockChatReasoningModelCatalog,
	models: [
		{
			...MockChatModel,
			id: "disabled-default-model-config",
			organization_id: MockChat.organization_id,
			model: "gpt-4o",
			display_name: "Disabled local default",
			enabled: false,
			is_default: true,
		},
		{
			...MockChatModel,
			id: "recovery-model-config",
			organization_id: MockChat.organization_id,
			model: "gpt-4.1",
			display_name: "Usable local model",
			enabled: true,
			is_default: false,
		},
	],
};

const unsetChatPersonalModelOverride = (
	context: ChatPersonalModelOverride["context"],
): ChatPersonalModelOverride => ({
	context,
	// The API reports chat_default for an unset root override.
	mode: context === "root" ? "chat_default" : "deployment_default",
	model_config_id: "",
	is_set: false,
});

export const MockUnsetUserChatPersonalModelOverrides: UserChatPersonalModelOverridesResponse =
	{
		enabled: true,
		root: unsetChatPersonalModelOverride("root"),
		general: unsetChatPersonalModelOverride("general"),
		explore: unsetChatPersonalModelOverride("explore"),
		deployment_defaults: {
			general: { context: "general", model_config_id: "" },
			explore: { context: "explore", model_config_id: "" },
		},
	};

// Prices are micro-units per million tokens.
export const MockGPT5ModelPrice: AIModelPrice = {
	provider: "openai",
	model: "gpt-5",
	input_price: 1250000,
	output_price: 10000000,
	cache_read_price: 125000,
	cache_write_price: null,
	cache_write_1h_price: null,
	tiers: [],
	source: "default",
	created_at: MOCK_TIMESTAMP,
	updated_at: MOCK_TIMESTAMP,
};

export const MockClaudeSonnetModelPrice: AIModelPrice = {
	provider: "anthropic",
	model: "claude-sonnet-4-6",
	input_price: 3000000,
	output_price: 15000000,
	cache_read_price: 300000,
	cache_write_price: 3750000,
	cache_write_1h_price: 6000000,
	tiers: [
		{
			threshold_tokens: 200000,
			input_price: 6000000,
			output_price: 22500000,
			cache_read_price: 600000,
			cache_write_price: 7500000,
			cache_write_1h_price: 12000000,
		},
		{
			threshold_tokens: 500000,
			input_price: 9000000,
			output_price: 30000000,
			cache_read_price: null,
			cache_write_price: 10000000,
			cache_write_1h_price: null,
		},
	],
	source: "custom",
	created_at: MOCK_TIMESTAMP,
	updated_at: MOCK_TIMESTAMP,
};

// An input price below $0.0001 per million tokens renders as a threshold
// rather than an exact value.
export const MockGPT5BelowThresholdModelPrice: AIModelPrice = {
	...MockGPT5ModelPrice,
	input_price: 50,
	output_price: null,
	cache_read_price: null,
};
