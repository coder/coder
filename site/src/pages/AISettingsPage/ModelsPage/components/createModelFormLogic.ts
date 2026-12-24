import * as Yup from "yup";
import type * as TypesGen from "#/api/typesGenerated";
import { AIProviderTypes } from "#/api/typesGenerated";
import { normalizeProvider } from "#/modules/aiModels/helpers";
import { reapplyKnownModelDefaults } from "#/modules/aiModels/knownModels/applyKnownModelDefaults";
import { findKnownModelByCanonicalId } from "#/modules/aiModels/knownModels/catalog";
import {
	buildInitialModelFormValues,
	buildModelConfigFromForm,
	deepGet,
	deepSet,
	emptyModelConfigFormState,
	type ModelFormValues,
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

/**
 * One Coder Agents configuration card. `id` keys the card in the list.
 * `appliedDefaults` maps each field path that a known model filled to the
 * value it wrote, so a later identifier can replace it.
 */
export type ConfigurationValues = {
	id: string;
	appliedDefaults: Record<string, unknown>;
} & ConfigurationFormValues;

/** Values of the create model form. */
export type CreateModelFormValues = {
	model: string;
	displayName: string;
	/**
	 * The display name a known model filled in, or blank. A display name that
	 * still equals it counts as untouched, so a later pick can replace it.
	 */
	appliedDisplayName: string;
	prices: PriceInputs;
	configurations: ConfigurationValues[];
};

/** A blank form: no price and no configurations. */
export const initialCreateModelFormValues: CreateModelFormValues = {
	model: "",
	displayName: "",
	appliedDisplayName: "",
	prices: priceToInputs(null),
	configurations: [],
};

/** Which optional sections of the form the user's permissions show. */
export type CreateModelFormAccess = {
	/** The server needs `ai_model_config` update to set a price. */
	canSetPrice: boolean;
	/** The server needs `chat_model_config` create to add a configuration. */
	canAddConfigurations: boolean;
};

/**
 * Validates the form, skipping the sections that `access` hides. Provider
 * config fields are validated separately by `configurationFieldErrors`.
 */
export const createModelValidationSchema = ({
	canSetPrice,
	canAddConfigurations,
}: CreateModelFormAccess) =>
	Yup.object({
		model: Yup.string().trim().required("Model identifier is required."),
		...(canSetPrice && { prices: priceInputsSchema }),
		...(canAddConfigurations && {
			configurations: Yup.array().of(configurationValidationSchema(undefined)),
		}),
	});

/**
 * How many price fields are blank while others are set. Blank fields of a
 * partly set price are unpriced: they don't fall back to the site-wide price.
 */
export const countUnpricedFields = (prices: PriceInputs): number => {
	const blank = priceFields.filter(([, key]) => prices[key].trim() === "");
	return blank.length === priceFields.length ? 0 : blank.length;
};

/**
 * Leaves out the price and the configurations that `access` hides. The form
 * keeps them, so they come back when the admin switches to an organization
 * that shows them again.
 */
export const withoutHiddenValues = (
	values: CreateModelFormValues,
	{ canSetPrice, canAddConfigurations }: CreateModelFormAccess,
): CreateModelFormValues => ({
	...values,
	prices: canSetPrice ? values.prices : initialCreateModelFormValues.prices,
	configurations: canAddConfigurations ? values.configurations : [],
});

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
 * Narrows a provider type from the Coder Agents API, which types it as a
 * string, to an AI Governance provider type.
 */
const asAIProviderType = (value: string): TypesGen.AIProviderType | undefined =>
	AIProviderTypes.find((type) => type === value);

/**
 * Builds the request that creates the model, its price and its
 * configurations, or returns undefined while a configuration's provider
 * option is invalid or the provider type is unknown. A price with every
 * field blank is left out, so the site-wide price applies.
 */
export const buildCreateAIModelRequest = (
	values: CreateModelFormValues,
	{ providerId, providerType }: { providerId: string; providerType: string },
): TypesGen.CreateAIModelRequest | undefined => {
	const aiProviderType = asAIProviderType(providerType);
	const configurations: TypesGen.CreateAIModelCoderAgentsConfiguration[] = [];
	for (const configuration of values.configurations) {
		const parsed =
			aiProviderType && parseConfigurationValues(aiProviderType, configuration);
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

/** Blanks the fields that still hold a default, for an unknown model. */
const clearAppliedDefaults = (
	values: ModelFormValues,
	initialValues: ModelFormValues,
	appliedDefaults: Readonly<Record<string, unknown>>,
): ModelFormValues => {
	const next = structuredClone(values);
	for (const [path, value] of Object.entries(appliedDefaults)) {
		const segments = path.split(".");
		if (deepGet(next, segments) === value) {
			deepSet(
				next as Record<string, unknown>,
				segments,
				deepGet(initialValues, segments),
			);
		}
	}
	return next;
};

/**
 * Fills a card with the defaults of the known model that the provider and
 * identifier name. Fields that still hold an earlier model's defaults take
 * the new ones, or go blank when the model isn't known. Fields the admin
 * edited stay. The display name stays as it is, so a blank one inherits the
 * model's display name.
 */
export const applyConfigurationDefaults = (
	configuration: ConfigurationValues,
	providerType: string,
	model: string,
): ConfigurationValues => {
	const provider = normalizeProvider(providerType);
	const initialValues = buildInitialModelFormValues();
	const values: ModelFormValues = {
		...initialValues,
		model: model.trim(),
		contextLimit: configuration.contextLimit,
		compressionThreshold: configuration.compressionThreshold,
		config: configuration.config,
	};
	const knownModel = findKnownModelByCanonicalId(provider, model.trim());
	const result: {
		values: ModelFormValues;
		appliedDefaults: Record<string, unknown>;
	} = knownModel
		? reapplyKnownModelDefaults({
				values,
				initialValues,
				provider,
				knownModel,
				appliedDefaults: configuration.appliedDefaults,
			})
		: {
				values: clearAppliedDefaults(
					values,
					initialValues,
					configuration.appliedDefaults,
				),
				appliedDefaults: {},
			};
	const { displayName: _, ...appliedDefaults } = result.appliedDefaults;
	return {
		...configuration,
		contextLimit: result.values.contextLimit,
		compressionThreshold: result.values.compressionThreshold,
		config: result.values.config,
		appliedDefaults,
	};
};

/** A new card, filled with the defaults of the model it is added to. */
export const newConfiguration = (
	providerType: string,
	model: string,
): ConfigurationValues =>
	applyConfigurationDefaults(
		{
			id: generateUUID(),
			appliedDefaults: {},
			displayName: "",
			contextLimit: "",
			compressionThreshold: "",
			config: structuredClone(emptyModelConfigFormState),
		},
		providerType,
		model,
	);

/**
 * Fills the model's display name and every card with the defaults of the
 * known model that the provider and identifier name. Values that still hold
 * an earlier pick's defaults take the new ones, or go blank when the model
 * isn't known, as after a provider switch. Values the admin edited stay.
 */
export const applyModelDefaults = (
	values: CreateModelFormValues,
	providerType: string,
	model: string,
): CreateModelFormValues => {
	const knownModel = findKnownModelByCanonicalId(
		normalizeProvider(providerType),
		model.trim(),
	);
	const nameUntouched = values.displayName === values.appliedDisplayName;
	const appliedDisplayName = nameUntouched
		? (knownModel?.displayName ?? "")
		: values.appliedDisplayName;
	return {
		...values,
		model,
		displayName: nameUntouched ? appliedDisplayName : values.displayName,
		appliedDisplayName,
		configurations: values.configurations.map((configuration) =>
			applyConfigurationDefaults(configuration, providerType, model),
		),
	};
};

/** The name a card shows when its own display name is blank. */
export const inheritedDisplayName = (values: CreateModelFormValues): string =>
	values.displayName.trim() || values.model.trim();
