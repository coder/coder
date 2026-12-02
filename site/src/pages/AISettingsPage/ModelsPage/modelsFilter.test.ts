import { describe, expect, it } from "vitest";
import { filterModels, parseModelsFilter } from "./modelsFilter";
import { mockBedrockClaude, mockClaude, mockGPT5 } from "./testFixtures";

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
