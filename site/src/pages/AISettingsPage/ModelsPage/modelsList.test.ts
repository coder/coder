import { describe, expect, it } from "vitest";
import type { AIModel } from "#/api/typesGenerated";
import { getKnownModelsForProvider } from "#/modules/aiModels/knownModels/catalog";
import {
	MockDefaultOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";
import {
	aiModelDisplayName,
	filterAIModels,
	filterModels,
	parseModelsFilter,
	sortAIModels,
	sortModels,
} from "./modelsList";
import {
	MockAnthropicProviderState,
	MockBedrockProviderState,
	MockOpenAIProviderState,
	mockAIModelClaude,
	mockAIModelGPT5,
	mockAIModelTwoAgentConfigs,
	mockBedrockClaude,
	mockClaude,
	mockGPT5,
	mockSecondOrganizationClaude,
} from "./testFixtures";

describe("parseModelsFilter", () => {
	it("reads every organization, the last provider, and the free text, ignoring case", () => {
		expect(
			parseModelsFilter(
				"Organization:Alpha organization:beta PROVIDER:OpenAI provider:Anthropic Sonnet",
			),
		).toEqual({
			organizations: ["alpha", "beta"],
			provider: "anthropic",
			search: "sonnet",
		});
	});
});

describe("filterModels", () => {
	const models = [mockGPT5, mockClaude, mockBedrockClaude];
	const providerNameByID = new Map([
		["prov-openai", "openai"],
		["prov-anthropic", "anthropic"],
		["prov-bedrock", "bedrock"],
	]);
	const providerByID = new Map(
		[
			MockOpenAIProviderState,
			MockAnthropicProviderState,
			MockBedrockProviderState,
		].map((state) => [state.key, state]),
	);
	const filterIDs = (query: string) =>
		filterModels(
			models,
			parseModelsFilter(query),
			providerNameByID,
			providerByID,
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

describe("aiModelDisplayName", () => {
	const configuration = (displayName: string) => ({
		...mockGPT5,
		display_name: displayName,
	});
	const unnamed: AIModel = { ...mockAIModelGPT5, display_name: "" };

	it.each([
		{
			name: "the model's own display name",
			model: {
				...mockAIModelGPT5,
				coder_agents_configurations: [configuration("Other")],
			},
			expected: "GPT-5",
		},
		{
			name: "the name every configuration shares",
			model: {
				...unnamed,
				coder_agents_configurations: [
					configuration("Fast GPT"),
					configuration("Fast GPT"),
					configuration(""),
				],
			},
			expected: "Fast GPT",
		},
		{
			name: "the model ID when configurations disagree",
			model: {
				...unnamed,
				model: "unlisted-model",
				coder_agents_configurations: [configuration("A"), configuration("B")],
			},
			expected: "unlisted-model",
		},
		{
			name: "the model ID without configurations",
			model: {
				...unnamed,
				model: "unlisted-model",
				coder_agents_configurations: [],
			},
			expected: "unlisted-model",
		},
	])("shows $name", ({ model, expected }) => {
		expect(aiModelDisplayName(model)).toBe(expected);
	});

	it("shows the catalog name for a known model ID, but not for an alias", () => {
		const known = getKnownModelsForProvider("anthropic").find(
			(knownModel) => knownModel.aliases.length > 0,
		);
		if (!known) {
			throw new Error("the catalog has no Anthropic model with an alias");
		}
		const anthropicModel: AIModel = {
			...unnamed,
			provider: { ...unnamed.provider, type: "anthropic" },
			coder_agents_configurations: [],
		};
		expect(
			aiModelDisplayName({ ...anthropicModel, model: known.modelIdentifier }),
		).toBe(known.displayName);
		// An alias can be a different model, so it keeps its own ID.
		expect(
			aiModelDisplayName({ ...anthropicModel, model: known.aliases[0] }),
		).toBe(known.aliases[0]);
		// Configurations that disagree fall through to the catalog name.
		expect(
			aiModelDisplayName({
				...anthropicModel,
				model: known.modelIdentifier,
				coder_agents_configurations: [configuration("A"), configuration("B")],
			}),
		).toBe(known.displayName);
		// The configurations' shared name wins over the catalog name, whether
		// one configuration has it or several agree on it.
		expect(
			aiModelDisplayName({
				...anthropicModel,
				model: known.modelIdentifier,
				coder_agents_configurations: [configuration("Ours")],
			}),
		).toBe("Ours");
		expect(
			aiModelDisplayName({
				...anthropicModel,
				model: known.modelIdentifier,
				coder_agents_configurations: [
					configuration("Ours"),
					configuration(""),
					configuration("Ours"),
				],
			}),
		).toBe("Ours");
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
	it("orders models in one organization by display name, then provider label", () => {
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
