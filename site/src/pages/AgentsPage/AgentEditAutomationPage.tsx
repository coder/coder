import { useFormik } from "formik";
import { useEffect, useId, useRef, useState } from "react";
import {
	useIsMutating,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { Navigate, useLocation, useParams } from "react-router";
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
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { AutomationActions } from "./AgentAutomationsPage/AutomationActions";
import {
	AutomationPageLayout,
	AutomationRetryButton,
	AutomationSetupSection,
} from "./components/AutomationForm/AutomationPageLayout";
import { useAutomationResources } from "./components/AutomationForm/useAutomationResources";
import { normalizeLocationSearch } from "./components/ChatsSidebar/locationSearch";
import { DeleteAutomationDialog } from "./components/DeleteAutomationDialog";
import { useDialogFocusReturn } from "./components/useDialogFocusReturn";

/** The update endpoint only accepts enabled, so other settings are read-only. */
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

type EditAutomationFormProps = {
	automation: ChatAutomation;
	canUpdate: boolean | undefined;
};

const EditAutomationForm: React.FC<EditAutomationFormProps> = ({
	automation,
	canUpdate,
}) => {
	const switchId = useId();
	const headingRef = useRef<HTMLHeadingElement>(null);
	useEffect(() => {
		headingRef.current?.focus();
	}, []);
	const queryClient = useQueryClient();
	const mutationFilter = chatAutomationMutationFilter(automation);
	const busy = useIsMutating(mutationFilter) > 0;
	const editable = canUpdate === true && !busy;
	const { organizations } = useDashboard();
	const update = useMutation(
		updateChatAutomation(
			queryClient,
			automation.organization_id,
			automation.id,
		),
	);
	const form = useFormik<UpdateChatAutomationRequest>({
		initialValues: { enabled: automation.enabled },
		enableReinitialize: true,
		onSubmit: ({ enabled }, helpers) => {
			if (
				!editable ||
				queryClient.isMutating(mutationFilter) ||
				enabled === automation.enabled
			) {
				helpers.setSubmitting(false);
				return;
			}
			update.mutate(enabled, {
				onSuccess: (saved) =>
					helpers.resetForm({ values: { enabled: saved.enabled } }),
				onSettled: () => helpers.setSubmitting(false),
			});
		},
	});
	const resources = useAutomationResources(
		automation,
		automation.target_mode === "new_chat",
	);
	const isPending = update.isPending;
	const switchDisabled = isPending || !editable;
	const canSubmit = form.dirty && editable;
	return (
		<>
			{canUpdate === false && (
				<p className="m-0 text-sm text-content-secondary">
					You do not have permission to update this automation.
				</p>
			)}
			<AutomationSetupSection
				automation={automation}
				headingRef={headingRef}
				action={
					<label
						htmlFor={switchId}
						className="ml-auto flex shrink-0 items-center gap-2 self-center text-sm font-medium"
					>
						<Switch
							id={switchId}
							checked={form.values.enabled}
							disabled={switchDisabled}
							onCheckedChange={(value) => {
								update.reset();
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
				isPending={isPending}
				submitError={update.error}
			/>
		</>
	);
};

export default AgentEditAutomationPage;
