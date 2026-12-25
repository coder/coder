import { describe, expect, it } from "vitest";
import { getKnownModelsForProvider } from "#/modules/aiModels/knownModels/catalog";
import {
	applyConfigurationDefaults,
	applyModelDefaults,
	buildCreateAIModelRequest,
	type CreateModelFormValues,
	countUnpricedFields,
	createModelValidationSchema,
	initialCreateModelFormValues,
	newConfiguration,
} from "./createModelFormLogic";

const blankPrices = initialCreateModelFormValues.prices;

const gpt5: CreateModelFormValues = {
	...initialCreateModelFormValues,
	model: "gpt-5",
};
const provider = { providerId: "p1", providerType: "openai" };

describe("buildCreateAIModelRequest", () => {
	it("leaves the price unset when every price field is blank", () => {
		const req = buildCreateAIModelRequest(gpt5, provider);
		expect(req).toEqual({ provider_id: "p1", model: "gpt-5" });
	});

	it("sends blank fields of a partial price as unpriced and keeps zero", () => {
		const req = buildCreateAIModelRequest(
			{
				...gpt5,
				prices: { ...blankPrices, input_price: "1.25", output_price: "0" },
			},
			provider,
		);
		expect(req?.price).toEqual({
			input_price: 1_250_000,
			output_price: 0,
			cache_read_price: null,
			cache_write_price: null,
		});
	});

	it("sends each configuration and omits a blank configuration name", () => {
		const req = buildCreateAIModelRequest(
			{
				...gpt5,
				displayName: " GPT 5 ",
				configurations: [
					{
						...newConfiguration("openai", "unknown-model"),
						displayName: "  ",
						contextLimit: "1000",
						compressionThreshold: "70",
					},
					{
						...newConfiguration("openai", "unknown-model"),
						displayName: "Fast",
						contextLimit: "2000",
					},
				],
			},
			provider,
		);
		expect(req?.display_name).toBe("GPT 5");
		expect(req?.coder_agents_configurations).toEqual([
			{ enabled: true, context_limit: 1000, compression_threshold: 70 },
			{ enabled: true, display_name: "Fast", context_limit: 2000 },
		]);
	});

	it("builds no request while a configuration option is invalid", () => {
		const configuration = newConfiguration("openai", "unknown-model");
		const req = buildCreateAIModelRequest(
			{
				...gpt5,
				configurations: [
					{
						...configuration,
						contextLimit: "1000",
						config: {
							...configuration.config,
							reasoningEffort: { default: "high", max: "low" },
						},
					},
				],
			},
			provider,
		);
		expect(req).toBeUndefined();
	});
});

describe("createModelValidationSchema", () => {
	it.each(["1e3", "-1", "0.0000001"])("rejects the price %s", (price) => {
		expect(
			createModelValidationSchema({
				canSetPrice: true,
				canAddConfigurations: true,
			}).isValidSync({
				...gpt5,
				prices: { ...blankPrices, input_price: price },
			}),
		).toBe(false);
	});

	it("skips a price that the user can't set", () => {
		expect(
			createModelValidationSchema({
				canSetPrice: false,
				canAddConfigurations: true,
			}).isValidSync({
				...gpt5,
				prices: { ...blankPrices, input_price: "abc" },
			}),
		).toBe(true);
	});

	it("skips the configurations when the user can't add them", () => {
		const schema = (canAddConfigurations: boolean) =>
			createModelValidationSchema({ canSetPrice: true, canAddConfigurations });
		const values = {
			...gpt5,
			configurations: [
				{ ...newConfiguration("openai", "custom"), contextLimit: "" },
			],
		};
		expect(schema(true).isValidSync(values)).toBe(false);
		expect(schema(false).isValidSync(values)).toBe(true);
	});
});

describe("countUnpricedFields", () => {
	it.each([
		{ name: "no price", prices: blankPrices, expected: 0 },
		{
			name: "one set field",
			prices: { ...blankPrices, input_price: "1" },
			expected: 3,
		},
		{
			name: "a zero and a set field",
			prices: { ...blankPrices, input_price: "0", output_price: "2" },
			expected: 2,
		},
		{
			name: "a full price",
			prices: {
				input_price: "1",
				output_price: "1",
				cache_read_price: "1",
				cache_write_price: "1",
			},
			expected: 0,
		},
	])("counts the unpriced fields of $name", ({ prices, expected }) => {
		expect(countUnpricedFields(prices)).toBe(expected);
	});
});

describe("newConfiguration", () => {
	it("fills a known model's context limit", () => {
		const knownModel = getKnownModelsForProvider("openai")[0];
		const configuration = newConfiguration(
			"openai",
			knownModel.modelIdentifier,
		);
		expect(configuration.contextLimit).not.toBe("");
		expect(configuration.displayName).toBe("");
	});

	it("leaves the context limit blank for an unknown model", () => {
		expect(newConfiguration("openai", "unknown-model").contextLimit).toBe("");
	});
});

const openAIModel = getKnownModelsForProvider("openai")[0];
const anthropicModel = getKnownModelsForProvider("anthropic")[0];

describe("applyConfigurationDefaults", () => {
	it("clears the defaults of a model the new provider doesn't know", () => {
		const card = newConfiguration("openai", openAIModel.modelIdentifier);
		const next = applyConfigurationDefaults(
			card,
			"anthropic",
			openAIModel.modelIdentifier,
		);
		expect(next.contextLimit).toBe("");
		expect(next.appliedDefaults).toEqual({});
	});

	it("keeps a value the admin edited", () => {
		const card = {
			...newConfiguration("openai", openAIModel.modelIdentifier),
			contextLimit: "1234",
		};
		const next = applyConfigurationDefaults(
			card,
			"anthropic",
			openAIModel.modelIdentifier,
		);
		expect(next.contextLimit).toBe("1234");
	});
});

describe("applyModelDefaults", () => {
	it("names the model after the known model picked after a provider switch", () => {
		const picked = applyModelDefaults(
			initialCreateModelFormValues,
			"openai",
			openAIModel.modelIdentifier,
		);
		expect(picked.displayName).toBe(openAIModel.displayName);
		const switched = applyModelDefaults(
			picked,
			"anthropic",
			openAIModel.modelIdentifier,
		);
		expect(switched.displayName).toBe("");
		const repicked = applyModelDefaults(
			switched,
			"anthropic",
			anthropicModel.modelIdentifier,
		);
		expect(repicked.displayName).toBe(anthropicModel.displayName);
	});

	it("keeps a display name the admin typed", () => {
		const next = applyModelDefaults(
			{ ...initialCreateModelFormValues, displayName: "Mine" },
			"openai",
			openAIModel.modelIdentifier,
		);
		expect(next.displayName).toBe("Mine");
	});
});
