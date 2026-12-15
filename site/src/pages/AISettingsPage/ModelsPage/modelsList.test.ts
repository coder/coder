import { describe, expect, it } from "vitest";
import type { AIModel } from "#/api/typesGenerated";
import {
	MockAIProviderOpenAI,
	MockDefaultOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";
import {
	filterAIModels,
	filterModels,
	parseModelsFilter,
	providerFilterNamesByID,
	sortAIModels,
	sortModels,
} from "./modelsList";
import {
	mockAIModelClaude,
	mockAIModelGPT5,
	mockAIModelTwoAgentConfigs,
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
	const filterIDs = (
		query: string,
		models = [mockAIModelGPT5, mockAIModelClaude],
	) =>
		filterAIModels(models, parseModelsFilter(query)).map((model) => model.id);

	it("matches a provider by provider.name", () => {
		expect(filterIDs("provider:anthropic")).toEqual([mockAIModelClaude.id]);
	});

	it("matches free text against the provider label the row shows", () => {
		const unlabelledProviderModel: AIModel = {
			...mockAIModelClaude,
			provider: { ...mockAIModelClaude.provider, display_name: "" },
		};
		expect(filterIDs("anthropic", [unlabelledProviderModel])).toEqual([
			mockAIModelClaude.id,
		]);
	});
});

describe("providerFilterNamesByID", () => {
	it("gives a reused name only to the live provider", () => {
		const live = { ...MockAIProviderOpenAI, id: "prov-live" };
		const replaced = { ...live, id: "prov-replaced", deleted: true };
		const deleted = {
			...live,
			id: "prov-deleted",
			name: "openai-old",
			deleted: true,
		};
		expect(
			Object.fromEntries(providerFilterNamesByID([replaced, live, deleted])),
		).toEqual({ "prov-live": live.name, "prov-deleted": "openai-old" });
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

	it("orders models in one organization by the name the row shows, then provider label", () => {
		const providerLabelByID = new Map([
			["prov-openai", "OpenAI"],
			["prov-anthropic", "Anthropic"],
		]);
		// Its model ID sorts first, so ordering by model ID fails.
		const named = {
			...mockGPT5,
			id: "model-named",
			model: "aaa",
			display_name: "Zulu",
		};
		const unnamedOpenAI = {
			...mockGPT5,
			id: "model-unnamed-openai",
			model: "mike",
			display_name: "",
		};
		const unnamedAnthropic = {
			...mockClaude,
			id: "model-unnamed-anthropic",
			model: "mike",
			display_name: "",
		};
		expect(
			sortModels(
				[named, unnamedOpenAI, unnamedAnthropic],
				[MockDefaultOrganization],
				providerLabelByID,
			).map((model) => model.id),
		).toEqual([unnamedAnthropic.id, unnamedOpenAI.id, named.id]);
	});
});

describe("sortAIModels", () => {
	it("orders models in one organization by provider type, then model ID", () => {
		expect(
			sortAIModels(
				[mockAIModelTwoAgentConfigs, mockAIModelGPT5, mockAIModelClaude],
				[MockDefaultOrganization],
			).map((model) => model.id),
		).toEqual([
			mockAIModelClaude.id,
			mockAIModelGPT5.id,
			mockAIModelTwoAgentConfigs.id,
		]);
	});
});
