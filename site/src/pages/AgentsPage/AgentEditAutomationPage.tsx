import { useFormik } from "formik";
import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { Navigate, useParams } from "react-router";
import {
	chatAutomation,
	updateChatAutomation,
} from "#/api/queries/chatAutomations";
import type { ChatAutomation } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import { Spinner } from "#/components/Spinner/Spinner";
import { Switch } from "#/components/Switch/Switch";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import type { AutomationFormValues } from "./components/AutomationForm/AutomationForm";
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
		<AutomationPageLayout title={query.data?.name ?? "Automations"}>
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
	const [draftEnabled, setDraftEnabled] = useState<boolean>();
	const enabled = draftEnabled ?? automation.enabled;
	const dirty = enabled !== automation.enabled;
	const { organizations } = useDashboard();
	const update = useMutation(
		updateChatAutomation(
			useQueryClient(),
			automation.organization_id,
			automation.id,
		),
	);
	const form = useFormik<AutomationFormValues>({
		initialValues: {
			organization_id: automation.organization_id,
			name: automation.name,
			prompt: automation.prompt,
			target_mode: automation.target_mode,
			schedule_cron: automation.schedule_cron ?? "",
			schedule_time_zone: automation.schedule_time_zone ?? "",
			target_chat_id: automation.target_chat_id ?? "",
			new_chat_model_config_id: automation.new_chat_model_config_id ?? "",
			project_id: automation.project_id ?? "",
		},
		enableReinitialize: true,
		onSubmit: (_, helpers) => {
			if (!dirty || queryFailed || update.isPending) {
				helpers.setSubmitting(false);
				return;
			}
			update.mutate(enabled, {
				onSuccess: () => setDraftEnabled(undefined),
				onSettled: () => helpers.setSubmitting(false),
			});
		},
	});
	const resources = useAutomationResources(
		form.values,
		automation.target_mode === "new_chat",
	);
	const isPending = update.isPending || form.isSubmitting;
	return (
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
						checked={enabled}
						disabled={isPending || queryFailed}
						onCheckedChange={(value) => {
							update.reset();
							setDraftEnabled(value === automation.enabled ? undefined : value);
						}}
					/>
					Enable
				</label>
			}
			isDirty={dirty}
			canSubmit={dirty && !queryFailed}
			form={form}
			organizations={organizations}
			resources={resources}
			isPending={isPending}
			submitError={update.error}
		/>
	);
};

export default AgentEditAutomationPage;
