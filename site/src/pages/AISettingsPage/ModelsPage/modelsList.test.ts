import { describe, expect, it } from "vitest";
import type { AIModel } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";
import {
	filterAIModels,
	filterModels,
	parseModelsFilter,
	sortAIModels,
	sortModels,
} from "./modelsList";
import {
	MockOpenAIAIModelProvider,
	mockAIModelGPT5,
	mockAIModelRetired,
	mockBedrockClaude,
	mockClaude,
	mockGPT5,
	mockSecondOrganizationClaude,
} from "./testFixtures";

describe("parseModelsFilter", () => {
	it("reads every organization, the last provider and state, and the free text, ignoring case", () => {
		expect(
			parseModelsFilter(
				"Organization:Alpha organization:beta PROVIDER:OpenAI provider:Anthropic Sonnet state:active STATE:Retired",
			),
		).toEqual({
			organizations: ["alpha", "beta"],
			provider: "anthropic",
			state: "retired",
			search: "sonnet",
		});
	});

	it("defaults the state to active when it is missing or invalid", () => {
		expect(parseModelsFilter("").state).toBe("active");
		expect(parseModelsFilter("state:bogus").state).toBe("active");
	});
});

describe("filterModels", () => {
	const models = [mockGPT5, mockClaude, mockBedrockClaude];
	const providerNameByID = new Map([
		["prov-openai", "openai"],
		["prov-anthropic", "anthropic"],
		["prov-bedrock", "bedrock"],
	]);
	const providerLabelByModelID = new Map([
		[mockGPT5.id, "OpenAI"],
		[mockClaude.id, "Anthropic"],
		[mockBedrockClaude.id, "AWS Bedrock"],
	]);
	const filterIDs = (query: string) =>
		filterModels(
			models,
			parseModelsFilter(query),
			providerNameByID,
			providerLabelByModelID,
		).map((model) => model.id);

	it("keeps the models of the provider named in the filter, ignoring case", () => {
		expect(filterIDs("provider:Anthropic")).toEqual([mockClaude.id]);
	});

	it("matches free text against the display name, model ID, and provider label", () => {
		expect(filterIDs("sonnet")).toEqual([mockClaude.id, mockBedrockClaude.id]);
		expect(filterIDs(mockGPT5.model)).toEqual([mockGPT5.id]);
		expect(filterIDs("aws")).toEqual([mockBedrockClaude.id]);
	});
});

describe("filterAIModels", () => {
	const anthropicModel: AIModel = {
		...mockAIModelGPT5,
		id: "ai-model-claude",
		model: "claude-sonnet",
		display_name: "Claude Sonnet",
		provider: {
			...MockOpenAIAIModelProvider,
			id: "prov-anthropic",
			name: "anthropic",
			display_name: "Anthropic",
			type: "anthropic",
		},
	};
	const models = [mockAIModelRetired, anthropicModel];
	const filterIDs = (query: string) =>
		filterAIModels(models, parseModelsFilter(query)).map((model) => model.id);

	it("matches a provider by provider.name", () => {
		expect(filterIDs("provider:anthropic")).toEqual(["ai-model-claude"]);
	});

	it("matches free text against the provider label", () => {
		expect(filterIDs("anthropic")).toEqual(["ai-model-claude"]);
	});

	it("matches only GPT-4.1 (Retired) for retired", () => {
		expect(filterIDs("retired")).toEqual([mockAIModelRetired.id]);
	});
});

describe("sortModels", () => {
	it("orders organizations by the label the Organization column shows", () => {
		// The names sort the other way round, so ordering by name fails.
		const organizations = [
			{ ...MockDefaultOrganization, display_name: "Zeta" },
			{ ...MockOrganization2, display_name: "Alpha" },
		];
		expect(
			sortModels(
				[mockClaude, mockSecondOrganizationClaude],
				organizations,
				new Map(),
			).map((model) => model.id),
		).toEqual([mockSecondOrganizationClaude.id, mockClaude.id]);
	});

	it("orders models in one organization by provider type, then model ID", () => {
		const providerTypeByID = new Map([
			["prov-openai", "openai"],
			["prov-anthropic", "anthropic"],
		]);
		const mockGPT5Mini = {
			...mockGPT5,
			id: "model-gpt-5-mini",
			model: "gpt-5-mini",
		};
		expect(
			sortModels(
				[mockGPT5Mini, mockGPT5, mockClaude],
				[MockDefaultOrganization],
				providerTypeByID,
			).map((model) => model.id),
		).toEqual([mockClaude.id, mockGPT5.id, mockGPT5Mini.id]);
	});
});

describe("sortAIModels", () => {
	const firstOrgModel = mockAIModelGPT5;
	const secondOrgModel: AIModel = {
		...mockAIModelGPT5,
		id: "ai-model-org-2",
		organization_id: MockOrganization2.id,
	};
	it("orders organizations by the label the Organization column shows", () => {
		// The names sort the other way round, so ordering by name fails.
		const organizations = [
			{ ...MockDefaultOrganization, display_name: "Zeta" },
			{ ...MockOrganization2, display_name: "Alpha" },
		];
		expect(
			sortAIModels([firstOrgModel, secondOrgModel], organizations).map(
				(model) => model.id,
			),
		).toEqual([secondOrgModel.id, firstOrgModel.id]);
	});

	it("orders models in one organization by provider type, then model ID", () => {
		const anthropicModel: AIModel = {
			...mockAIModelGPT5,
			id: "ai-model-anthropic",
			provider: { ...mockAIModelGPT5.provider, type: "anthropic" },
		};
		const gpt5MiniModel: AIModel = {
			...mockAIModelGPT5,
			id: "model-gpt-5-mini",
			model: "gpt-5-mini",
		};
		expect(
			sortAIModels(
				[gpt5MiniModel, mockAIModelGPT5, anthropicModel],
				[MockDefaultOrganization],
			).map((model) => model.id),
		).toEqual([anthropicModel.id, mockAIModelGPT5.id, gpt5MiniModel.id]);
	});
});
