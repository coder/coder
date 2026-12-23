import cronParser from "cron-parser";
import * as Yup from "yup";
import type { CreateChatAutomationRequest } from "#/api/typesGenerated";
import { maxCharacters } from "#/utils/formUtils";
import { timeZones } from "#/utils/timeZones";
import type { useAutomationResources } from "./useAutomationResources";

/** Empty selections use empty strings to keep inputs controlled. */
export type AutomationFormValues = Required<CreateChatAutomationRequest> & {
	organization_id: string;
};

/** A target replacement includes only the fields for the chosen mode. */
export const automationTarget = (values: AutomationFormValues) =>
	values.target_mode === "new_chat"
		? {
				target_mode: values.target_mode,
				new_chat_model_config_id: values.new_chat_model_config_id,
				...(values.project_id && { project_id: values.project_id }),
			}
		: {
				target_mode: values.target_mode,
				target_chat_id: values.target_chat_id,
			};

/** Validates fields shared by scheduled automation creation and editing. */
export const automationSchema = Yup.object({
	organization_id: Yup.string().required("Select an organization."),
	name: maxCharacters("Name", 128)
		.required("Enter a name.")
		.test(
			"no-null",
			"The name cannot contain null characters.",
			(value) => !value?.includes("\0"),
		),
	prompt: Yup.string()
		.required("Enter a prompt.")
		.test("nonblank", "Enter a prompt.", (value) => Boolean(value?.trim()))
		.test(
			"bytes",
			"Use a prompt of 131,072 bytes or fewer.",
			(value) => new TextEncoder().encode(value).length <= 131_072,
		)
		.test(
			"no-null",
			"The prompt cannot contain null characters.",
			(value) => !value?.includes("\0"),
		),
	schedule_cron: Yup.string()
		.trim()
		.required("Enter a five-field cron expression.")
		.test("cron", "Enter a valid five-field cron expression.", (value) => {
			if (value?.split(/\s+/).length !== 5) return false;
			// The server checks the minimum interval between scheduled runs.
			try {
				cronParser.parseExpression(value);
				return true;
			} catch {
				return false;
			}
		}),
	schedule_time_zone: Yup.string()
		.required("Select a time zone.")
		.oneOf(timeZones, "Select a time zone."),
	new_chat_model_config_id: Yup.string().when("target_mode", {
		is: "new_chat",
		then: (schema) => schema.required("Select a model."),
	}),
	target_chat_id: Yup.string().when("target_mode", {
		is: "existing_chat",
		then: (schema) => schema.required("Select a chat."),
	}),
});

/** Check selected IDs against the current organization catalogs. */
export const validateResources = (
	values: AutomationFormValues,
	{
		modelOptions,
		projects,
		chats,
	}: Pick<
		ReturnType<typeof useAutomationResources>,
		"modelOptions" | "projects" | "chats"
	>,
	organizationAllowed: boolean,
) => {
	const errors: Partial<Record<keyof AutomationFormValues, string>> = {};
	if (!organizationAllowed) {
		errors.organization_id = "Select an accessible organization.";
	}
	if (values.target_mode === "new_chat") {
		if (
			!modelOptions.some(
				(option) => option.id === values.new_chat_model_config_id,
			)
		) {
			errors.new_chat_model_config_id =
				"Select an available model in this organization.";
		}
		if (
			values.project_id &&
			!projects.some((project) => project.id === values.project_id)
		) {
			errors.project_id = "Select an available project or none.";
		}
	} else if (!chats.some((chat) => chat.id === values.target_chat_id)) {
		errors.target_chat_id =
			"Select one of your active chats in this organization.";
	}
	return errors;
};
