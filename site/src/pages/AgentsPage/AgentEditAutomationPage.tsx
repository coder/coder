import { useFormik } from "formik";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { Navigate, useParams } from "react-router";
import {
	chatAutomation,
	updateChatAutomation,
} from "#/api/queries/chatAutomations";
import type { ChatAutomation } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import type { CreateAutomationFormValues } from "./AgentCreateAutomationPage/AgentCreateAutomationForm";
import {
	AutomationLeaveDialog,
	AutomationSetupSection,
	useAutomationResources,
} from "./AgentCreateAutomationPage/AgentCreateAutomationPage";
import { AgentPageHeader } from "./components/AgentPageHeader";

const AgentEditAutomationPage: React.FC = () => {
	const { experiments } = useDashboard();
	const { organizationId, automationId } = useParams();
	if (
		!experiments.includes("chat-automations") ||
		!organizationId ||
		!automationId
	)
		return <Navigate to="/agents" replace />;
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
		<ScrollArea className="min-h-0 flex-1" viewportClassName="[&>div]:block!">
			<title>{pageTitle(query.data?.name ?? "Automations", "Agents")}</title>
			<AgentPageHeader
				mobileBack={{ to: "/agents/automations", label: "Automations" }}
			/>
			<div className="p-4 pt-8 pb-12 sm:pt-10">
				{query.isLoading && <p role="status">Loading automation…</p>}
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
			</div>
		</ScrollArea>
	);
};

const EditAutomationForm: React.FC<{
	automation: ChatAutomation;
	queryFailed: boolean;
}> = ({ automation, queryFailed }) => {
	const { organizations } = useDashboard();
	const update = useMutation(
		updateChatAutomation(
			useQueryClient(),
			automation.organization_id,
			automation.id,
		),
	);
	const form = useFormik<CreateAutomationFormValues>({
		initialValues: {
			organization_id: automation.organization_id,
			name: automation.name,
			prompt: automation.prompt,
			enabled: automation.enabled,
			target_mode: automation.target_mode,
			schedule_cron: automation.schedule_cron ?? "",
			schedule_time_zone: automation.schedule_time_zone ?? "",
			target_chat_id: automation.target_chat_id ?? "",
			new_chat_model_config_id: automation.new_chat_model_config_id ?? "",
			project_id: automation.project_id ?? "",
		},
		enableReinitialize: true,
		onSubmit: ({ enabled }, helpers) => {
			if (enabled === undefined || enabled === automation.enabled) {
				helpers.setSubmitting(false);
				return;
			}
			update.mutate(enabled, { onSettled: () => helpers.setSubmitting(false) });
		},
	});
	const resources = useAutomationResources(
		form.values,
		automation.target_mode === "new_chat",
	);
	const isPending = update.isPending || form.isSubmitting;
	return (
		<>
			<AutomationSetupSection
				automation={automation}
				resourcesValid={form.dirty && !queryFailed}
				form={form}
				organizations={organizations}
				resources={resources}
				isPending={isPending}
				submitError={form.dirty ? update.error : undefined}
			/>
			<AutomationLeaveDialog
				editing
				isDirty={form.dirty}
				isPending={isPending}
			/>
		</>
	);
};
export default AgentEditAutomationPage;
