import { useFormik } from "formik";
import { useEffect, useId, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { Navigate, useParams } from "react-router";
import {
	chatAutomation,
	chatAutomationPermissionKey,
	chatAutomationPermissions,
	updateChatAutomation,
} from "#/api/queries/chatAutomations";
import type {
	ChatAutomation,
	UpdateChatAutomationRequest,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import { Spinner } from "#/components/Spinner/Spinner";
import { Switch } from "#/components/Switch/Switch";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	AutomationPageLayout,
	AutomationSetupSection,
} from "./components/AutomationForm/AutomationPageLayout";
import { useAutomationResources } from "./components/AutomationForm/useAutomationResources";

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
	return (
		<AutomationPageLayout title={query.data?.name ?? "Edit automation"}>
			{query.isLoading && (
				<div role="status" className="flex items-center gap-2">
					<Spinner loading /> Loading automation…
				</div>
			)}
			{query.error && (
				<ErrorAlert
					error={query.error}
					actions={
						<RetryButton
							isRetrying={query.isFetching}
							onRetry={() => void query.refetch()}
						/>
					}
				/>
			)}
			{query.data && (
				<EditAutomationForm
					queryFailed={query.isError}
					automation={query.data}
				/>
			)}
		</AutomationPageLayout>
	);
};

type EditAutomationFormProps = {
	automation: ChatAutomation;
	queryFailed: boolean;
};

const EditAutomationForm: React.FC<EditAutomationFormProps> = ({
	automation,
	queryFailed,
}) => {
	const switchId = useId();
	const headingRef = useRef<HTMLHeadingElement>(null);
	useEffect(() => {
		headingRef.current?.focus();
	}, []);
	const permissions = useQuery(chatAutomationPermissions([automation]));
	const canUpdate = permissions.isSuccess
		? Boolean(
				permissions.data[chatAutomationPermissionKey(automation, "update")],
			)
		: undefined;
	const editable = canUpdate === true && !queryFailed;
	const { organizations } = useDashboard();
	const update = useMutation(
		updateChatAutomation(
			useQueryClient(),
			automation.organization_id,
			automation.id,
		),
	);
	const form = useFormik<UpdateChatAutomationRequest>({
		initialValues: { enabled: automation.enabled },
		enableReinitialize: true,
		onSubmit: ({ enabled }, helpers) => {
			if (!editable || update.isPending || enabled === automation.enabled) {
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
			{permissions.error && (
				<ErrorAlert
					error={permissions.error}
					actions={
						<RetryButton
							isRetrying={permissions.isFetching}
							onRetry={() => void permissions.refetch()}
						/>
					}
				/>
			)}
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
