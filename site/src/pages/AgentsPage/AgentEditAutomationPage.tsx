import { type FormikProps, useFormik } from "formik";
import isEqual from "lodash/isEqual";
import { useEffect, useId, useRef, useState } from "react";
import {
	useIsMutating,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { Navigate, useLocation, useParams } from "react-router";
import { isApiError, mapApiErrorToFieldErrors } from "#/api/errors";
import {
	chatAutomation,
	chatAutomationMutationFilter,
	chatAutomationPermissionKey,
	chatAutomationPermissions,
	updateChatAutomation,
} from "#/api/queries/chatAutomations";
import type {
	ChatAutomation,
	UpdateChatAutomationRequest,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Spinner } from "#/components/Spinner/Spinner";
import { Switch } from "#/components/Switch/Switch";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { AutomationActions } from "./AgentAutomationsPage/AutomationActions";
import {
	AutomationPageLayout,
	AutomationRetryButton,
	AutomationSetupSection,
} from "./components/AutomationForm/AutomationPageLayout";
import {
	type AutomationFormValues,
	automationSchema,
	automationTarget,
	validateResources,
} from "./components/AutomationForm/automationValues";
import { useAutomationResources } from "./components/AutomationForm/useAutomationResources";
import { normalizeLocationSearch } from "./components/ChatsSidebar/locationSearch";
import { DeleteAutomationDialog } from "./components/DeleteAutomationDialog";
import { useDialogFocusReturn } from "./components/useDialogFocusReturn";

/** Edit a saved automation within its original organization. */
const AgentEditAutomationPage: React.FC = () => {
	const { experiments } = useDashboard();
	const { organizationId, automationId } = useParams();
	if (
		!experiments.includes("chat-automations") ||
		!organizationId ||
		!automationId
	) {
		return <Navigate to="/agents" replace />;
	}
	return (
		<AutomationEditor
			key={automationId}
			organizationId={organizationId}
			automationId={automationId}
		/>
	);
};

type AutomationEditorProps = { organizationId: string; automationId: string };

const AutomationEditor: React.FC<AutomationEditorProps> = ({
	organizationId,
	automationId,
}) => {
	const query = useQuery(chatAutomation(organizationId, automationId));
	const loadError = query.error && (
		<ErrorAlert
			error={query.error}
			actions={
				<AutomationRetryButton
					isRetrying={query.isFetching}
					onRetry={() => void query.refetch()}
				/>
			}
		/>
	);
	if (!query.data) {
		return (
			<AutomationPageLayout title="Edit automation">
				{query.isLoading && (
					<div role="status" className="flex items-center gap-2">
						<Spinner loading /> Loading automation…
					</div>
				)}
				{loadError}
			</AutomationPageLayout>
		);
	}
	return (
		<LoadedAutomationEditor automation={query.data} loadError={loadError} />
	);
};

type LoadedAutomationEditorProps = {
	automation: ChatAutomation;
	loadError: React.ReactElement | null;
};

const LoadedAutomationEditor: React.FC<LoadedAutomationEditorProps> = ({
	automation,
	loadError,
}) => {
	const location = useLocation();
	const { rememberTrigger, restoreFocus } = useDialogFocusReturn();
	const [deleteState, setDeleteState] = useState<"closed" | "open" | "deleted">(
		"closed",
	);
	const permissionsQuery = useQuery(chatAutomationPermissions([automation]));
	const permissions =
		permissionsQuery.isSuccess && !loadError
			? permissionsQuery.data
			: undefined;
	const canUpdate = permissions
		? Boolean(permissions[chatAutomationPermissionKey(automation, "update")])
		: undefined;

	if (deleteState === "deleted") {
		return (
			<Navigate
				to={{
					pathname: "/agents/automations",
					search: normalizeLocationSearch(location.search),
				}}
				replace
			/>
		);
	}
	return (
		<AutomationPageLayout
			title={automation.name}
			actions={
				!loadError && (
					<AutomationActions
						variant="editor"
						automation={automation}
						permissions={permissions}
						isCheckingPermissions={permissionsQuery.isFetching}
						onMenuTrigger={rememberTrigger}
						onDeleteAutomation={() => setDeleteState("open")}
					/>
				)
			}
		>
			{loadError}
			{permissionsQuery.error && (
				<ErrorAlert
					error={permissionsQuery.error}
					actions={
						<AutomationRetryButton
							isRetrying={permissionsQuery.isFetching}
							onRetry={() => void permissionsQuery.refetch()}
						/>
					}
				/>
			)}
			<EditAutomationForm automation={automation} canUpdate={canUpdate} />
			<DeleteAutomationDialog
				permissions={permissions}
				automation={automation}
				isOpen={deleteState === "open"}
				onCancel={() => setDeleteState("closed")}
				onDeleted={() => setDeleteState("deleted")}
				onCloseAutoFocus={restoreFocus}
			/>
		</AutomationPageLayout>
	);
};

const savedValues = (automation: ChatAutomation): AutomationFormValues => ({
	organization_id: automation.organization_id,
	name: automation.name,
	enabled: automation.enabled,
	prompt: automation.prompt,
	schedule_cron: automation.schedule_cron ?? "",
	schedule_time_zone: automation.schedule_time_zone ?? "",
	target_mode: automation.target_mode,
	target_chat_id: automation.target_chat_id ?? "",
	new_chat_model_config_id: automation.new_chat_model_config_id ?? "",
	project_id: automation.project_id ?? "",
});

const changedSettings = (
	values: AutomationFormValues,
	initial: AutomationFormValues,
): UpdateChatAutomationRequest => {
	const target = automationTarget(values);
	return {
		...(values.enabled !== initial.enabled && { enabled: values.enabled }),
		...(values.name.trim() !== initial.name && { name: values.name.trim() }),
		...(values.prompt !== initial.prompt && { prompt: values.prompt }),
		...(values.schedule_cron.trim() !== initial.schedule_cron && {
			schedule_cron: values.schedule_cron.trim(),
		}),
		...(values.schedule_time_zone !== initial.schedule_time_zone && {
			schedule_time_zone: values.schedule_time_zone,
		}),
		...(!isEqual(target, automationTarget(initial)) && target),
	};
};

// Adopt server changes to untouched fields without normalizing in-progress
// text or combining parts of two different targets.
function refreshDraft(
	form: FormikProps<AutomationFormValues>,
	saved: AutomationFormValues,
) {
	const { initialValues: initial, values } = form;
	if (form.isSubmitting || isEqual(initial, saved)) return;
	form.resetForm({ values: saved });
	if (!form.dirty) return;
	const targetChanged = !isEqual(
		automationTarget(values),
		automationTarget(initial),
	);
	const merged = {
		...saved,
		...(targetChanged && {
			target_mode: values.target_mode,
			target_chat_id: values.target_chat_id,
			new_chat_model_config_id: values.new_chat_model_config_id,
			project_id: values.project_id,
		}),
	};
	for (const field of [
		"name",
		"prompt",
		"schedule_cron",
		"schedule_time_zone",
	] as const) {
		if (values[field] !== initial[field]) merged[field] = values[field];
	}
	if (values.enabled !== initial.enabled) merged.enabled = values.enabled;
	form.setFormikState((state) => ({
		...state,
		values: merged,
		errors: form.errors,
		touched: form.touched,
	}));
}

const nameAndPromptSchema = automationSchema.pick(["name", "prompt"]);
const scheduleSchema = automationSchema.omit([
	"target_chat_id",
	"new_chat_model_config_id",
]);

type EditAutomationFormProps = {
	automation: ChatAutomation;
	canUpdate: boolean | undefined;
};

function useEditAutomationForm(
	automation: ChatAutomation,
	canUpdate: boolean,
	canEditSchedule: boolean,
) {
	const queryClient = useQueryClient();
	const mutationFilter = chatAutomationMutationFilter(automation);
	const busy = useIsMutating(mutationFilter) > 0;
	const update = useMutation(
		updateChatAutomation(
			queryClient,
			automation.organization_id,
			automation.id,
		),
	);

	const saved = savedValues(automation);
	const form = useFormik<AutomationFormValues>({
		initialValues: saved,
		validationSchema: canEditSchedule ? scheduleSchema : nameAndPromptSchema,
		onSubmit: async (_, helpers) => {
			if (!canSubmit || queryClient.isMutating(mutationFilter)) return;
			try {
				const result = await update.mutateAsync(changes);
				helpers.resetForm({ values: savedValues(result) });
			} catch (error) {
				if (isApiError(error)) {
					helpers.setErrors(mapApiErrorToFieldErrors(error.response.data));
				}
			}
		},
	});
	const resources = useAutomationResources(
		form.values,
		form.values.target_mode === "new_chat" || (canEditSchedule && canUpdate),
	);
	const changes = changedSettings(form.values, form.initialValues);
	const targetValid =
		changes.target_mode === undefined ||
		Object.keys(validateResources(form.values, resources, true)).length === 0;
	const editable = canUpdate && !busy;
	const canSubmit = editable && targetValid && Object.keys(changes).length > 0;
	refreshDraft(form, saved);
	const submitError = isEqual(changes, update.variables) ? update.error : null;
	return { form, resources, canSubmit, submitError, editable };
}

const EditAutomationForm: React.FC<EditAutomationFormProps> = ({
	automation,
	canUpdate,
}) => {
	const switchId = useId();
	const headingRef = useRef<HTMLHeadingElement>(null);
	useEffect(() => {
		headingRef.current?.focus();
	}, []);
	const { organizations } = useDashboard();
	const { user } = useAuthenticated();
	const owner = user.id === automation.owner_id;
	const { form, resources, canSubmit, submitError, editable } =
		useEditAutomationForm(
			automation,
			canUpdate === true,
			owner && automation.kind === "schedule",
		);
	return (
		<>
			{canUpdate === false && (
				<p className="m-0 text-sm text-content-secondary">
					You do not have permission to update this automation.
				</p>
			)}
			{canUpdate && !owner && (
				<p className="m-0 text-sm text-content-secondary">
					Only the owner can edit this automation’s settings.
				</p>
			)}
			<AutomationSetupSection
				automation={automation}
				headingRef={headingRef}
				readOnly={!owner || !canUpdate}
				action={
					<label
						htmlFor={switchId}
						className="ml-auto flex shrink-0 items-center gap-2 self-center text-sm font-medium"
					>
						<Switch
							id={switchId}
							checked={form.values.enabled}
							disabled={form.isSubmitting || !editable}
							onCheckedChange={(value) => {
								void form.setFieldValue("enabled", value);
							}}
						/>
						Enable
					</label>
				}
				canSubmit={canSubmit}
				form={form}
				organizations={organizations}
				resources={resources}
				isPending={form.isSubmitting}
				submitError={submitError}
			/>
		</>
	);
};

export default AgentEditAutomationPage;
