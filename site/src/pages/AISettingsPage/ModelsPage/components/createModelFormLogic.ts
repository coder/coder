import * as Yup from "yup";
import type * as TypesGen from "#/api/typesGenerated";
import { normalizeProvider } from "#/modules/aiModels/helpers";
import { applyKnownModelDefaults } from "#/modules/aiModels/knownModels/applyKnownModelDefaults";
import { findKnownModelByCanonicalId } from "#/modules/aiModels/knownModels/catalog";
import {
	buildInitialModelFormValues,
	buildModelConfigFromForm,
} from "#/modules/aiModels/modelConfigFormLogic";
import { generateUUID } from "#/utils/random";
import {
	type ConfigurationFormValues,
	configurationValidationSchema,
	parseConfigurationValues,
} from "../ModelPage/configurationRequests";
import {
	inputsToPrice,
	type PriceInputs,
	priceFields,
	priceInputsSchema,
	priceToInputs,
} from "../ModelPage/modelPricing";

/** One Coder Agents configuration card. `id` keys the card in the list. */
export type ConfigurationValues = { id: string } & ConfigurationFormValues;

/** Values of the create model form. */
export type CreateModelFormValues = {
	model: string;
	displayName: string;
	prices: PriceInputs;
	configurations: ConfigurationValues[];
};

/** A blank form: no price and no configurations. */
export const initialCreateModelFormValues: CreateModelFormValues = {
	model: "",
	displayName: "",
	prices: priceToInputs(null),
	configurations: [],
};

/**
 * Validates the form. Provider config fields are validated separately by
 * `configurationFieldErrors`.
 */
export const createModelValidationSchema = Yup.object({
	model: Yup.string().trim().required("Model identifier is required."),
	prices: priceInputsSchema,
	configurations: Yup.array().of(configurationValidationSchema(undefined)),
});

/**
 * How many price fields are blank while others are set. Blank fields of a
 * partly set price are unpriced: they don't fall back to the site-wide price.
 */
export const countUnpricedFields = (prices: PriceInputs): number => {
	const blank = priceFields.filter(([, key]) => prices[key].trim() === "");
	return blank.length === priceFields.length ? 0 : blank.length;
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

/**
 * Builds the request that creates the model, its price and its
 * configurations, or returns undefined while a configuration's provider
 * option is invalid. A price with every field blank is left out, so the
 * site-wide price applies.
 */
export const buildCreateAIModelRequest = (
	values: CreateModelFormValues,
	{ providerId, providerType }: { providerId: string; providerType: string },
): TypesGen.CreateAIModelRequest | undefined => {
	const configurations: TypesGen.CreateAIModelCoderAgentsConfiguration[] = [];
	for (const configuration of values.configurations) {
		const parsed = parseConfigurationValues(providerType, configuration);
		if (!parsed) {
			return undefined;
		}
		configurations.push({
			enabled: true,
			// A blank name falls back to the model's display name on the server.
			...(parsed.displayName && { display_name: parsed.displayName }),
			...(parsed.contextLimit !== null && {
				context_limit: parsed.contextLimit,
			}),
			...(parsed.compressionThreshold !== null && {
				compression_threshold: parsed.compressionThreshold,
			}),
			...(parsed.modelConfig && { model_config: parsed.modelConfig }),
		});
	}
	const displayName = values.displayName.trim();
	const hasPrice = priceFields.some(
		([, key]) => values.prices[key].trim() !== "",
	);
	return {
		provider_id: providerId,
		model: values.model.trim(),
		...(displayName && { display_name: displayName }),
		...(hasPrice && { price: inputsToPrice(values.prices) }),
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
