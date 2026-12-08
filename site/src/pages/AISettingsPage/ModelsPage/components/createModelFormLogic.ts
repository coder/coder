import * as Yup from "yup";
import type * as TypesGen from "#/api/typesGenerated";
import { normalizeProvider } from "#/modules/aiModels/helpers";
import { applyKnownModelDefaults } from "#/modules/aiModels/knownModels/applyKnownModelDefaults";
import { findKnownModelByCanonicalId } from "#/modules/aiModels/knownModels/catalog";
import {
	buildInitialModelFormValues,
	buildModelConfigFromForm,
	compressionThresholdSchema,
	contextLimitSchema,
	type ModelFormValues,
	parsePositiveInteger,
	parseThresholdInteger,
} from "#/modules/aiModels/modelConfigFormLogic";
import { dollarsToMicros } from "#/utils/currency";
import { generateUUID } from "#/utils/random";

/** One Coder Agents configuration card. `id` keys the card in the list. */
export type ConfigurationValues = { id: string } & Pick<
	ModelFormValues,
	"displayName" | "contextLimit" | "compressionThreshold" | "config"
>;

/** Dollar amounts per million tokens, as typed. Blank means not set. */
type PriceValues = {
	input: string;
	output: string;
	cacheRead: string;
	cacheWrite: string;
};

/** Values of the create model form. */
export type CreateModelFormValues = {
	model: string;
	displayName: string;
	prices: PriceValues;
	configurations: ConfigurationValues[];
};

/** The price inputs, in display order. */
export const priceFields: ReadonlyArray<{
	key: keyof PriceValues;
	label: string;
}> = [
	{ key: "input", label: "Input" },
	{ key: "output", label: "Output" },
	{ key: "cacheRead", label: "Cache read" },
	{ key: "cacheWrite", label: "Cache write" },
];

/** A blank form: no price and no configurations. */
export const initialCreateModelFormValues: CreateModelFormValues = {
	model: "",
	displayName: "",
	prices: { input: "", output: "", cacheRead: "", cacheWrite: "" },
	configurations: [],
};

const isValidPrice = (value: string): boolean => {
	const trimmed = value.trim();
	if (trimmed === "") return true;
	const parsed = Number(trimmed);
	return Number.isFinite(parsed) && parsed >= 0;
};

const priceSchema = Yup.string().test(
	"price",
	"Enter a price of 0 or more.",
	(value) => isValidPrice(value ?? ""),
);

/**
 * Validates the form. Provider config fields are validated separately by
 * `configurationFieldErrors`.
 */
export const createModelValidationSchema = Yup.object({
	model: Yup.string().trim().required("Model identifier is required."),
	prices: Yup.object({
		input: priceSchema,
		output: priceSchema,
		cacheRead: priceSchema,
		cacheWrite: priceSchema,
	}),
	configurations: Yup.array().of(
		Yup.object({
			contextLimit: contextLimitSchema,
			compressionThreshold: compressionThresholdSchema,
		}),
	),
});

/**
 * How many price fields are blank while others are set. Blank fields of a
 * partly set price are unpriced: they don't fall back to the site-wide price.
 */
export const countUnpricedFields = (prices: PriceValues): number => {
	const blank = priceFields.filter(({ key }) => prices[key].trim() === "");
	return blank.length === priceFields.length ? 0 : blank.length;
};

const priceToMicros = (value: string): number | null =>
	value.trim() === "" ? null : dollarsToMicros(value);

/** Returns undefined when every field is blank, so the site-wide price applies. */
const buildPriceRequest = (
	prices: PriceValues,
): TypesGen.AIModelTokenPrices | undefined => {
	if (priceFields.every(({ key }) => prices[key].trim() === "")) {
		return undefined;
	}
	return {
		input_price: priceToMicros(prices.input),
		output_price: priceToMicros(prices.output),
		cache_read_price: priceToMicros(prices.cacheRead),
		cache_write_price: priceToMicros(prices.cacheWrite),
	};
};

/** Provider config errors for each card, keyed by card index. */
export const configurationFieldErrors = (
	providerType: string,
	configurations: readonly ConfigurationValues[],
): Record<string, string>[] =>
	configurations.map(
		(configuration) =>
			buildModelConfigFromForm(providerType, configuration.config).fieldErrors,
	);

/** Builds the request that creates the model, its price and its configurations. */
export const buildCreateAIModelRequest = (
	values: CreateModelFormValues,
	{ providerId, providerType }: { providerId: string; providerType: string },
): TypesGen.CreateAIModelRequest => {
	const displayName = values.displayName.trim();
	const configurations = values.configurations.map(
		(configuration): TypesGen.CreateAIModelCoderAgentsConfiguration => {
			const configDisplayName = configuration.displayName.trim();
			const contextLimit = parsePositiveInteger(configuration.contextLimit);
			const threshold = parseThresholdInteger(
				configuration.compressionThreshold,
			);
			const { modelConfig } = buildModelConfigFromForm(
				providerType,
				configuration.config,
			);
			return {
				enabled: true,
				// A blank name falls back to the model's display name on the server.
				...(configDisplayName && { display_name: configDisplayName }),
				...(contextLimit !== null && { context_limit: contextLimit }),
				...(threshold !== null && { compression_threshold: threshold }),
				...(modelConfig && { model_config: modelConfig }),
			};
		},
	);
	const price = buildPriceRequest(values.prices);
	return {
		provider_id: providerId,
		model: values.model.trim(),
		...(displayName && { display_name: displayName }),
		...(price && { price }),
		...(configurations.length > 0 && {
			coder_agents_configurations: configurations,
		}),
	};
};

/**
 * A new card, filled with the known model's defaults when the provider and
 * identifier name one. The display name stays blank so the card inherits the
 * model's display name.
 */
export const newConfiguration = (
	providerType: string,
	model: string,
): ConfigurationValues => {
	const provider = normalizeProvider(providerType);
	const initial = buildInitialModelFormValues();
	const knownModel = findKnownModelByCanonicalId(provider, model.trim());
	const values = knownModel
		? applyKnownModelDefaults({
				values: initial,
				initialValues: initial,
				provider,
				knownModel,
			}).values
		: initial;
	return {
		id: generateUUID(),
		displayName: "",
		contextLimit: values.contextLimit,
		compressionThreshold: values.compressionThreshold,
		config: values.config,
	};
};

/** The name a card shows when its own display name is blank. */
export const inheritedDisplayName = (values: CreateModelFormValues): string =>
	values.displayName.trim() || values.model.trim();
