import * as Yup from "yup";
import type {
	AIModel,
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

/** Validates a panel's fields, except the provider options. */
export const configurationValidationSchema = Yup.object({
	displayName: Yup.string(),
	contextLimit: contextLimitSchema,
	compressionThreshold: compressionThresholdSchema,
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

/** Parses the panel values, or returns undefined while an option is invalid. */
const parseConfigurationValues = (
	model: AIModel,
	values: ConfigurationFormValues,
) => {
	const { modelConfig, fieldErrors } = buildModelConfigFromForm(
		model.provider.type,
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
 * The changes to send for a saved configuration. The provider and model come
 * from the AI Governance model, so they never change here.
 */
export const configurationUpdateRequest = (
	model: AIModel,
	configuration: ChatModel,
	values: ConfigurationFormValues,
): UpdateChatModelRequest | undefined => {
	const parsed = parseConfigurationValues(model, values);
	if (!parsed) {
		return undefined;
	}
	const { displayName, contextLimit, compressionThreshold } = parsed;
	return {
		...(displayName !== configuration.display_name && {
			display_name: displayName,
		}),
		...(contextLimit !== null &&
			contextLimit !== configuration.context_limit && {
				context_limit: contextLimit,
			}),
		...(compressionThreshold !== null &&
			compressionThreshold !== configuration.compression_threshold && {
				compression_threshold: compressionThreshold,
			}),
		// An omitted model_config keeps the stored options, so clearing the
		// last field must send an empty config to replace them.
		model_config: parsed.modelConfig ?? {},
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
	const parsed = parseConfigurationValues(model, values);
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
