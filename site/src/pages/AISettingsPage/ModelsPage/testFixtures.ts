import type {
	AIModel,
	AIModelProvider,
	AIModelTokenPrices,
	AIProvider,
	ChatModel,
	ChatModelProviderDescriptor,
} from "#/api/typesGenerated";
import type { ProviderState } from "#/modules/aiModels/providerStates";
import { MockChatModelProviderDescriptor } from "#/testHelpers/chatModels";
import {
	MockAIProviderAnthropic,
	MockAIProviderBedrock,
	MockAIProviderOpenAI,
	MockDefaultOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";

const now = "2026-02-18T12:00:00.000Z";

const MockOpenAIProviderDescriptor: ChatModelProviderDescriptor = {
	...MockChatModelProviderDescriptor,
	id: "prov-openai",
};

const MockAnthropicProviderDescriptor: ChatModelProviderDescriptor = {
	...MockOpenAIProviderDescriptor,
	id: "prov-anthropic",
	type: "anthropic",
	display_name: "Anthropic",
};

export const mockGPT5: ChatModel = {
	id: "model-gpt5",
	organization_id: MockDefaultOrganization.id,
	ai_provider_id: "prov-openai",
	model: "gpt-5",
	display_name: "GPT-5",
	enabled: true,
	is_default: true,
	context_limit: 200000,
	compression_threshold: 70,
	created_at: now,
	updated_at: now,
};

export const mockClaude: ChatModel = {
	...mockGPT5,
	id: "model-claude",
	ai_provider_id: "prov-anthropic",
	model: "claude-sonnet-4-6",
	display_name: "Claude Sonnet 4.6",
	is_default: false,
};

export const mockSecondOrganizationClaude: ChatModel = {
	...mockClaude,
	id: "model-claude-org-2",
	organization_id: MockOrganization2.id,
	model: "claude-opus-4-1",
	display_name: "Claude Opus 4.1",
};

export const mockDisabledModel: ChatModel = {
	...mockGPT5,
	id: "model-disabled",
	model: "gpt-4o-mini",
	display_name: "GPT-4o mini",
	is_default: false,
	enabled: false,
	context_limit: 128000,
};

export const MockOpenAIProviderState: ProviderState = {
	key: "prov-openai",
	provider: "openai",
	label: "OpenAI",
	providerDescriptor: MockOpenAIProviderDescriptor,
	models: [mockGPT5, mockDisabledModel],
	hasEffectiveAPIKey: true,
	allowUserAPIKey: false,
};

export const MockAnthropicProviderState: ProviderState = {
	...MockOpenAIProviderState,
	key: "prov-anthropic",
	provider: "anthropic",
	label: "Anthropic",
	providerDescriptor: MockAnthropicProviderDescriptor,
	models: [mockClaude],
};

export const MockAnthropicProviderStateInTwoOrganizations: ProviderState = {
	...MockAnthropicProviderState,
	models: [mockClaude, mockSecondOrganizationClaude],
};

const MockGoogleProviderDescriptor: ChatModelProviderDescriptor = {
	...MockOpenAIProviderDescriptor,
	id: "prov-google",
	type: "google",
	display_name: "Google",
};

export const MockGoogleProviderState: ProviderState = {
	...MockOpenAIProviderState,
	key: "prov-google",
	provider: "google",
	label: "Google",
	providerDescriptor: MockGoogleProviderDescriptor,
	models: [],
};

const MockBedrockProviderDescriptor: ChatModelProviderDescriptor = {
	...MockOpenAIProviderDescriptor,
	id: "prov-bedrock",
	type: "bedrock",
	display_name: "AWS Bedrock",
};

export const mockBedrockClaude: ChatModel = {
	...mockClaude,
	id: "model-bedrock-claude",
	ai_provider_id: "prov-bedrock",
	model: "anthropic.claude-sonnet-4-5",
	display_name: "Claude Sonnet 4.5 (Bedrock)",
};

export const MockBedrockProviderState: ProviderState = {
	...MockOpenAIProviderState,
	key: "prov-bedrock",
	provider: "bedrock",
	label: "AWS Bedrock",
	providerDescriptor: MockBedrockProviderDescriptor,
	models: [mockBedrockClaude],
};

export const MockAzureProviderState: ProviderState = {
	...MockOpenAIProviderState,
	key: "prov-azure",
	provider: "azure",
	label: "Azure OpenAI",
	providerDescriptor: {
		...MockOpenAIProviderDescriptor,
		id: "prov-azure",
		type: "azure",
		display_name: "Azure OpenAI",
	},
	models: [],
};

const MockOpenAICompatProviderDescriptor: ChatModelProviderDescriptor = {
	...MockOpenAIProviderDescriptor,
	id: "prov-openai-compat",
	type: "openai-compat",
	display_name: "Internal Gateway",
};

export const mockOpenAICompatModel: ChatModel = {
	...mockGPT5,
	id: "model-openai-compat",
	ai_provider_id: "prov-openai-compat",
	model: "llama-3.3-70b",
	display_name: "Llama 3.3 70B",
	is_default: false,
};

export const MockOpenAICompatProviderState: ProviderState = {
	...MockOpenAIProviderState,
	key: "prov-openai-compat",
	provider: "openai-compat",
	label: "Internal Gateway",
	providerDescriptor: MockOpenAICompatProviderDescriptor,
	models: [mockOpenAICompatModel],
};

const MockDisabledProviderDescriptor: ChatModelProviderDescriptor = {
	...MockOpenAIProviderDescriptor,
	id: "prov-openai-disabled",
	display_name: "OpenAI Secondary",
	enabled: false,
};

export const mockProviderDisabledModel: ChatModel = {
	...mockGPT5,
	id: "model-provider-disabled",
	ai_provider_id: "prov-openai-disabled",
	model: "gpt-4o-secondary",
	display_name: "GPT-4o Secondary",
	is_default: false,
};

export const MockDisabledProviderState: ProviderState = {
	...MockOpenAIProviderState,
	key: "prov-openai-disabled",
	provider: "openai",
	label: "OpenAI Secondary",
	providerDescriptor: MockDisabledProviderDescriptor,
	models: [mockProviderDisabledModel],
};

export const MockCopilotProviderState: ProviderState = {
	...MockOpenAIProviderState,
	key: "prov-copilot",
	provider: "copilot",
	label: "GitHub Copilot",
	providerDescriptor: {
		...MockOpenAIProviderDescriptor,
		id: "prov-copilot",
		type: "copilot",
		display_name: "GitHub Copilot",
	},
	models: [],
};

export const mockOrphanedModel: ChatModel = {
	...mockGPT5,
	id: "model-orphaned",
	ai_provider_id: "prov-orphaned",
	model: "gpt-4o-orphaned",
	display_name: "Orphaned Model",
	is_default: false,
	enabled: true,
};

/** Deployment AI providers whose IDs match the fixture models' providers. */
export const MockModelAIProviders: AIProvider[] = [
	{ ...MockAIProviderOpenAI, id: "prov-openai" },
	{ ...MockAIProviderAnthropic, id: "prov-anthropic" },
	{ ...MockAIProviderBedrock, id: "prov-bedrock" },
];

export const MockOpenAIAIModelProvider: AIModelProvider = {
	id: "prov-openai",
	name: "openai",
	display_name: "OpenAI",
	type: "openai",
	deleted: false,
};

export const mockAIModelGPT5: AIModel = {
	id: "ai-model-gpt5",
	organization_id: MockDefaultOrganization.id,
	provider: MockOpenAIAIModelProvider,
	model: "gpt-5",
	display_name: "GPT-5",
	state: "active",
	org_price_id: "org-price-gpt5",
	org_price: {
		input_price: 1.25,
		output_price: 10.0,
		cache_read_price: 0.0,
		cache_write_price: 0.0,
	},
	price_source: "organization",
	site_wide_price: null,
	coder_agents_configurations: [mockGPT5],
	created_at: now,
	updated_at: now,
};

export const mockAIModelProviderDeleted: AIModel = {
	...mockAIModelGPT5,
	id: "ai-model-provider-deleted",
	model: "gpt-4.1",
	display_name: "GPT-4.1 (Provider Deleted)",
	provider: { ...MockOpenAIAIModelProvider, deleted: true },
};

export const mockAIModelRetired: AIModel = {
	...mockAIModelGPT5,
	id: "ai-model-retired",
	model: "gpt-5",
	display_name: "GPT-5 (Retired)",
	state: "retired",
};

export const mockAIModelNoGateway: AIModel = {
	...mockAIModelGPT5,
	id: "ai-model-no-gateway",
	model: "gpt-4.1",
	display_name: "GPT-4.1 (no gateway)",
	org_price_id: null,
	org_price: {
		input_price: null,
		output_price: null,
		cache_read_price: null,
		cache_write_price: null,
	},
	price_source: "none",
};

export const mockAIModelTwoAgentConfigs: AIModel = {
	...mockAIModelGPT5,
	id: "ai-model-two-agent-configs",
	model: "gpt-5",
	display_name: "GPT-5 (Two Agent Configs)",
	coder_agents_configurations: [
		{ ...mockGPT5, model: "gpt-5" },
		{
			...mockGPT5,
			id: "gpt-5-mini-second",
			model: "gpt-5",
			is_default: false,
		},
	],
};

export const mockAIModelOrgPrice: AIModelTokenPrices = {
	input_price: 1_000_000,
	output_price: 8_000_000,
	cache_read_price: 100_000,
	cache_write_price: null,
};

export const mockAIModelSiteWidePrice: AIModelTokenPrices = {
	input_price: 1_250_000,
	output_price: 10_000_000,
	cache_read_price: 125_000,
	cache_write_price: 1_250_000,
};

export const mockAIModel: AIModel = {
	id: "ai-model-gpt5",
	organization_id: "org-1",
	provider: {
		id: "prov-openai",
		name: "openai",
		display_name: "OpenAI",
		type: "openai",
		deleted: false,
	},
	model: "gpt-5",
	display_name: "GPT-5",
	state: "active",
	org_price_id: "org-price-1",
	org_price: mockAIModelOrgPrice,
	price_source: "organization",
	site_wide_price: mockAIModelSiteWidePrice,
	coder_agents_configurations: [
		mockGPT5,
		{
			...mockDisabledModel,
			model: "gpt-5",
			display_name: "GPT-5 (low effort)",
		},
	],
	created_at: now,
	updated_at: now,
};

export const mockAIModelWithSiteWidePrice: AIModel = {
	...mockAIModel,
	org_price_id: null,
	org_price: {
		input_price: null,
		output_price: null,
		cache_read_price: null,
		cache_write_price: null,
	},
	price_source: "custom",
};
