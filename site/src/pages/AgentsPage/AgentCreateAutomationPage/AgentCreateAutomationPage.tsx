import { useFormik } from "formik";
import { useState } from "react";
import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { Navigate, useLocation } from "react-router";
import { isApiError, mapApiErrorToFieldErrors } from "#/api/errors";
import { createChatAutomation } from "#/api/queries/chatAutomations";
import { permittedOrganizations } from "#/api/queries/organizations";
import type { Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	getDefaultOrganizationId,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import {
	AutomationPageLayout,
	AutomationRetryButton,
	AutomationSetupSection,
} from "../components/AutomationForm/AutomationPageLayout";
import {
	type AutomationFormValues,
	automationSchema,
	automationTarget,
	validateResources,
} from "../components/AutomationForm/automationValues";
import { useAutomationResources } from "../components/AutomationForm/useAutomationResources";
import { normalizeLocationSearch } from "../components/ChatsSidebar/locationSearch";
import { buildAgentAutomationEditPath } from "../utils/navigation";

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
			enabled: true,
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
		validationSchema: automationSchema,
		onSubmit: async (values, helpers) => {
			const errors = validateResources(values, resources, canCreate);
			if (Object.keys(errors).length > 0) {
				helpers.setErrors(errors);
				return;
			}

			const req = {
				name: values.name.trim(),
				prompt: values.prompt,
				schedule_cron: values.schedule_cron.trim(),
				schedule_time_zone: values.schedule_time_zone,
				...automationTarget(values),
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
