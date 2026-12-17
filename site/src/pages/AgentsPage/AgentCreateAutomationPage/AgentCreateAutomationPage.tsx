import { useFormik } from "formik";
import { useRef, useState } from "react";
import { useMutation, useQueryClient } from "react-query";
import { Navigate } from "react-router";
import {
	type ApiErrorResponse,
	isApiError,
	mapApiErrorToFieldErrors,
} from "#/api/errors";
import { createChatAutomation } from "#/api/queries/chatAutomations";
import type {
	ChatAutomation,
	CreateChatAutomationRequest,
} from "#/api/typesGenerated";
import {
	getDefaultOrganizationId,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import { countCharacters } from "#/utils/formUtils";
import { timeZones } from "#/utils/timeZones";
import type { AutomationFormValues } from "../components/AutomationForm/AutomationForm";
import {
	AutomationPageLayout,
	AutomationSetupSection,
} from "../components/AutomationForm/AutomationPageLayout";
import { useAutomationResources } from "../components/AutomationForm/useAutomationResources";
import { buildAgentAutomationEditPath } from "../utils/navigation";

const validateAutomationText = (values: AutomationFormValues) => {
	const errors: Partial<Record<keyof AutomationFormValues, string>> = {};
	const name = values.name.trim();
	if (!name) {
		errors.name = "Enter a name.";
	} else if (countCharacters(name) > 128) {
		errors.name = "Use 128 characters or fewer.";
	} else if (name.includes("\0")) {
		errors.name = "The name cannot contain null characters.";
	}
	if (!values.prompt.trim()) {
		errors.prompt = "Enter a prompt.";
	} else if (new TextEncoder().encode(values.prompt).length > 131_072) {
		errors.prompt = "Use a prompt of 131,072 bytes or fewer.";
	} else if (values.prompt.includes("\0")) {
		errors.prompt = "The prompt cannot contain null characters.";
	}
	return errors;
};

const validate = (values: AutomationFormValues) => {
	const errors = validateAutomationText(values);
	if (!values.organization_id) {
		errors.organization_id = "Select an organization.";
	}
	if (values.target_mode === "new_chat") {
		if (!values.new_chat_model_config_id) {
			errors.new_chat_model_config_id = "Select a model.";
		}
	} else if (!values.target_chat_id) {
		errors.target_chat_id = "Select a chat.";
	}
	if (values.schedule_cron.trim().split(/\s+/).length !== 5) {
		errors.schedule_cron = "Enter a five-field cron expression.";
	}
	if (!timeZones.includes(values.schedule_time_zone)) {
		errors.schedule_time_zone = "Select a time zone.";
	}
	return errors;
};

const validateResources = (
	values: AutomationFormValues,
	{
		modelOptions,
		projects,
		chats,
	}: Pick<
		ReturnType<typeof useAutomationResources>,
		"modelOptions" | "projects" | "chats"
	>,
	canCreate: boolean,
) => {
	const errors: Partial<Record<keyof AutomationFormValues, string>> = {};
	if (!canCreate) {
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

/** Replaces the draft route with the saved automation editor on success. */
const AgentCreateAutomationPage: React.FC = () => {
	const { organizations, experiments } = useDashboard();
	const enabled = experiments.includes("chat-automations");
	const createMutation = useMutation(createChatAutomation(useQueryClient()));
	const submissionInFlight = useRef(false);
	const [submitError, setSubmitError] = useState<ApiErrorResponse>();
	const [created, setCreated] = useState<ChatAutomation>();

	const form = useFormik<AutomationFormValues>({
		initialValues: {
			organization_id:
				getDefaultOrganizationId(organizations) ?? organizations[0]?.id ?? "",
			name: "",
			prompt: "",
			target_mode: "new_chat",
			schedule_cron: "0 9 * * 1-5",
			schedule_time_zone: "UTC",
			target_chat_id: "",
			new_chat_model_config_id: "",
			project_id: "",
		},
		validateOnMount: true,
		validate,
		onSubmit: (values, helpers) => {
			if (submissionInFlight.current) {
				return;
			}
			const errors = validateResources(
				values,
				resources,
				enabled && Boolean(organization),
			);
			if (Object.keys(errors).length > 0) {
				helpers.setErrors(errors);
				helpers.setSubmitting(false);
				return;
			}

			const req: CreateChatAutomationRequest = {
				name: values.name.trim(),
				prompt: values.prompt,
				target_mode: values.target_mode,
				schedule_cron: values.schedule_cron.trim(),
				schedule_time_zone: values.schedule_time_zone,
				...(values.target_mode === "new_chat"
					? {
							new_chat_model_config_id: values.new_chat_model_config_id,
							...(values.project_id && { project_id: values.project_id }),
						}
					: {
							target_chat_id: values.target_chat_id,
						}),
			};
			submissionInFlight.current = true;
			setSubmitError(undefined);
			createMutation.mutate(
				{ organizationId: values.organization_id, req },
				{
					onSuccess: (response) => {
						setCreated(response);
						helpers.resetForm();
					},
					onError: (error) => {
						if (isApiError(error)) {
							helpers.setErrors(mapApiErrorToFieldErrors(error.response.data));
							setSubmitError({
								message: error.response.data.message,
								detail: error.response.data.detail,
							});
						} else {
							setSubmitError({
								message: "Could not confirm automation creation.",
								detail:
									"Check the automations list before retrying. The request may have succeeded.",
							});
						}
					},
					onSettled: () => {
						submissionInFlight.current = false;
						helpers.setSubmitting(false);
						createMutation.reset();
					},
				},
			);
		},
	});
	const organization = organizations.find(
		(item) => item.id === form.values.organization_id,
	);
	const resources = useAutomationResources(
		form.values,
		enabled && Boolean(organization) && !created,
	);
	const isPending = createMutation.isPending || form.isSubmitting;

	if (!enabled) {
		return <Navigate to="/agents" replace />;
	}

	if (created) {
		return <Navigate to={buildAgentAutomationEditPath(created)} replace />;
	}
	return (
		<AutomationPageLayout title="Create automation">
			<AutomationSetupSection
				isDirty={form.dirty}
				canSubmit={
					Object.keys(
						validateResources(form.values, resources, Boolean(organization)),
					).length === 0
				}
				form={form}
				organizations={organizations}
				resources={resources}
				isPending={isPending}
				submitError={submitError}
			/>
		</AutomationPageLayout>
	);
};

export default AgentCreateAutomationPage;
