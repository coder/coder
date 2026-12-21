import cronParser from "cron-parser";
import { useFormik } from "formik";
import { useState } from "react";
import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { Navigate, useLocation } from "react-router";
import * as Yup from "yup";
import { isApiError, mapApiErrorToFieldErrors } from "#/api/errors";
import { createChatAutomation } from "#/api/queries/chatAutomations";
import { permittedOrganizations } from "#/api/queries/organizations";
import type {
	CreateChatAutomationRequest,
	Organization,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	getDefaultOrganizationId,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import { maxCharacters } from "#/utils/formUtils";
import { timeZones } from "#/utils/timeZones";
import type { AutomationFormValues } from "../components/AutomationForm/AutomationForm";
import {
	AutomationPageLayout,
	AutomationRetryButton,
	AutomationSetupSection,
} from "../components/AutomationForm/AutomationPageLayout";
import { useAutomationResources } from "../components/AutomationForm/useAutomationResources";
import { normalizeLocationSearch } from "../components/ChatsSidebar/locationSearch";
import { buildAgentAutomationEditPath } from "../utils/navigation";

const validationSchema = Yup.object({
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
	const permitted = useQuery({
		...permittedOrganizations(
			{
				object: { resource_type: "chat_automation", owner_id: "me" },
				action: "create",
			},
			organizations,
		),
		enabled: enabled && organizations.length > 0,
		placeholderData: keepPreviousData,
	});
	const { data: allowed = [] } = permitted;
	const initialOrganizationId = useInitialOrganizationId(allowed);
	if (!enabled) return <Navigate to="/agents" replace />;
	return (
		<AutomationPageLayout title="Create automation">
			{permitted.isLoading && (
				<div role="status" className="flex items-center gap-2">
					<Spinner loading />
					Loading organizations…
				</div>
			)}
			{permitted.error && (
				<ErrorAlert
					error={permitted.error}
					actions={
						<AutomationRetryButton
							isRetrying={permitted.isFetching}
							onRetry={() => void permitted.refetch()}
						/>
					}
				/>
			)}
			{(initialOrganizationId ||
				permitted.data ||
				organizations.length === 0) && (
				<CreateAutomationForm
					key={initialOrganizationId}
					initialOrganizationId={initialOrganizationId}
					organizations={allowed}
					permissionsReady={permitted.isSuccess && !permitted.isPlaceholderData}
				/>
			)}
		</AutomationPageLayout>
	);
};

// Hold the first authorized default so refreshing permissions cannot unmount a dirty draft.
const useInitialOrganizationId = (organizations: readonly Organization[]) => {
	const [id, setId] = useState("");
	if (!id && organizations.length > 0) {
		setId(getDefaultOrganizationId(organizations) ?? organizations[0].id);
	}
	return id;
};

type CreateAutomationFormProps = {
	initialOrganizationId: string;
	organizations: readonly Organization[];
	permissionsReady: boolean;
};

const CreateAutomationForm: React.FC<CreateAutomationFormProps> = ({
	initialOrganizationId,
	organizations,
	permissionsReady,
}) => {
	const location = useLocation();
	const createMutation = useMutation(createChatAutomation(useQueryClient()));
	const form = useFormik<AutomationFormValues>({
		initialValues: {
			organization_id: initialOrganizationId,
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
		validationSchema,
		onSubmit: async (values, helpers) => {
			const errors = validateResources(values, resources, canCreate);
			if (Object.keys(errors).length > 0) {
				helpers.setErrors(errors);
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
			try {
				await createMutation.mutateAsync({
					organizationId: values.organization_id,
					req,
				});
			} catch (error) {
				if (isApiError(error)) {
					helpers.setErrors(mapApiErrorToFieldErrors(error.response.data));
				}
			}
		},
	});
	const canCreate =
		permissionsReady &&
		organizations.some((org) => org.id === form.values.organization_id);
	const resources = useAutomationResources(
		form.values,
		canCreate && !createMutation.isSuccess,
	);
	if (createMutation.isSuccess) {
		return (
			<Navigate
				to={{
					pathname: buildAgentAutomationEditPath(createMutation.data),
					search: normalizeLocationSearch(location.search),
				}}
				replace
			/>
		);
	}
	const { error } = createMutation;
	const submitError =
		isApiError(error) && error.response.status < 500
			? error.response.data
			: error && {
					message: "Could not confirm automation creation.",
					detail:
						"Check the automations list before retrying. The request may have succeeded.",
				};
	return (
		<AutomationSetupSection
			canSubmit={
				Object.keys(validateResources(form.values, resources, canCreate))
					.length === 0
			}
			form={form}
			organizations={organizations}
			resources={resources}
			isPending={createMutation.isPending || form.isSubmitting}
			submitError={submitError}
		/>
	);
};

export default AgentCreateAutomationPage;
