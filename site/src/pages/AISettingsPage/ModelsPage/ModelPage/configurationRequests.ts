import isEqual from "lodash/isEqual";
import * as Yup from "yup";
import type {
	AIModel,
	AIProviderType,
	ChatModel,
	CreateChatModelRequest,
	UpdateChatModelRequest,
} from "#/api/typesGenerated";
import {
	buildInitialModelFormValues,
	buildModelConfigFromForm,
	compressionThresholdSchema,
	contextLimitSchema,
	type ModelFormValues,
	parsePositiveInteger,
	parseThresholdInteger,
} from "#/modules/aiModels/modelConfigFormLogic";

/** The values of one Coder Agents configuration's panel. */
export type ConfigurationFormValues = Pick<
	ModelFormValues,
	"displayName" | "contextLimit" | "compressionThreshold" | "config"
>;

/** What the page lets the user do with the model's Coder Agents configurations. */
export type ConfigurationEditing = {
	canCreate: boolean;
	canUpdate: boolean;
	canDelete: boolean;
	canShare: boolean;
	/** The organization's default configuration, which may serve another model. */
	organizationDefault?: ChatModel;
	/** Until true, an undefined organizationDefault doesn't mean there is none. */
	organizationDefaultLoaded: boolean;
	/** Each resolves once the model shows the change, and rejects on failure. */
	onCreate: (req: CreateChatModelRequest) => Promise<unknown>;
	onUpdate: (id: string, req: UpdateChatModelRequest) => Promise<unknown>;
	onDelete: (id: string) => Promise<unknown>;
};

/**
 * Validates a panel's fields, except the provider options. An update can't
 * clear a stored display name or compression threshold, so a saved
 * configuration's panel requires them.
 */
export const configurationValidationSchema = (
	configuration: ChatModel | undefined,
) =>
	Yup.object({
		displayName: configuration?.display_name
			? Yup.string().trim().required("A saved display name can't be cleared.")
			: Yup.string(),
		contextLimit: contextLimitSchema,
		compressionThreshold: configuration
			? compressionThresholdSchema
					.trim()
					.required("A saved compression threshold can't be cleared.")
			: compressionThresholdSchema,
	});

/**
 * The panel values for a configuration. Without one, the values for a new
 * configuration.
 */
export const configurationFormValues = (
	configuration?: ChatModel,
): ConfigurationFormValues => {
	const { displayName, contextLimit, compressionThreshold, config } =
		buildInitialModelFormValues(configuration);
	return { displayName, contextLimit, compressionThreshold, config };
};

/**
 * Parses a configuration's values for a provider type, or returns undefined
 * while a provider option is invalid.
 */
export const parseConfigurationValues = (
	providerType: AIProviderType,
	values: ConfigurationFormValues,
) => {
	const { modelConfig, fieldErrors } = buildModelConfigFromForm(
		providerType,
		values.config,
	);
	if (Object.keys(fieldErrors).length > 0) {
		return undefined;
	}
	return {
		displayName: values.displayName.trim(),
		contextLimit: parsePositiveInteger(values.contextLimit),
		compressionThreshold: parseThresholdInteger(values.compressionThreshold),
		modelConfig,
	};
};

/**
 * The fields that differ from savedValues, so the fields the admin didn't
 * change keep what another admin stored since. The provider and model never
 * change here.
 */
export const configurationUpdateRequest = (
	model: AIModel,
	savedValues: ConfigurationFormValues,
	values: ConfigurationFormValues,
): UpdateChatModelRequest | undefined => {
	const parsed = parseConfigurationValues(model.provider.type, values);
	if (!parsed) {
		return undefined;
	}
	const { displayName, contextLimit, compressionThreshold, modelConfig } =
		parsed;
	const savedModelConfig = buildModelConfigFromForm(
		model.provider.type,
		savedValues.config,
	).modelConfig;
	return {
		...(displayName !== savedValues.displayName.trim() && {
			display_name: displayName,
		}),
		...(contextLimit !== null &&
			contextLimit !== parsePositiveInteger(savedValues.contextLimit) && {
				context_limit: contextLimit,
			}),
		...(compressionThreshold !== null &&
			compressionThreshold !==
				parseThresholdInteger(savedValues.compressionThreshold) && {
				compression_threshold: compressionThreshold,
			}),
		// An omitted model_config keeps the stored options, so clearing the
		// last field must send an empty config to replace them.
		...(!isEqual(modelConfig, savedModelConfig) && {
			model_config: modelConfig ?? {},
		}),
	};
};

/**
 * A new configuration for the AI Governance model. It starts enabled and is
 * never the default; the menu changes either once it's saved.
 */
export const configurationCreateRequest = (
	model: AIModel,
	values: ConfigurationFormValues,
): CreateChatModelRequest | undefined => {
	const parsed = parseConfigurationValues(model.provider.type, values);
	if (!parsed) {
		return undefined;
	}
	const { displayName, contextLimit, compressionThreshold, modelConfig } =
		parsed;
	return {
		ai_provider_id: model.provider.id,
		model: model.model,
		enabled: true,
		is_default: false,
		...(displayName && { display_name: displayName }),
		...(contextLimit !== null && { context_limit: contextLimit }),
		...(compressionThreshold !== null && {
			compression_threshold: compressionThreshold,
		}),
		...(modelConfig && { model_config: modelConfig }),
	};
};
