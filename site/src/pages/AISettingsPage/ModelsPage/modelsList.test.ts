import { describe, expect, it } from "vitest";
import {
	MockDefaultOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";
import { filterModels, parseModelsFilter, sortModels } from "./modelsList";
import {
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
