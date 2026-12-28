import { useMutation, useQuery, useQueryClient } from "react-query";
import { useParams, useSearchParams } from "react-router";
import { createChat } from "#/api/queries/chats";
import { templateWritingReadiness } from "#/api/queries/templateDrafts";
import {
	templateByName,
	templateFiles,
	templateVersion,
} from "#/api/queries/templates";
import type { Template, TemplateWritingReadiness } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import {
	TemplateAIEditNotice,
	TemplateAIEditPageView,
} from "./TemplateAIEditPageView";
import { NO_CHECK_PROGRESS, type NotReady } from "./templateSession";
import { useSessionActions, useSessionState } from "./useTemplateSession";

const CHAT_PARAM = "chat";

type SessionProps = {
	template: Template;
	templateLink: string;
};

const TemplateAIEditPage: React.FC = () => {
	const { organization = "default", template: templateName } = useParams() as {
		organization?: string;
		template: string;
	};
	const [searchParams] = useSearchParams();
	const chatId = searchParams.get(CHAT_PARAM);
	const templateQuery = useQuery(templateByName(organization, templateName));
	const getLink = useLinks();
	const { experiments } = useDashboard();

	if (templateQuery.error) {
		return (
			<div className="p-4">
				<ErrorAlert error={templateQuery.error} />
			</div>
		);
	}
	if (!templateQuery.data) {
		return <Loader />;
	}
	const template = templateQuery.data;
	const templateLink = getLink(
		linkToTemplate(template.organization_name, template.name),
	);
	// Without the experiment the server refuses the readiness and draft calls,
	// so the page starts no session and says why, for a new one and an old one.
	if (!experiments.includes("ai-template-writing")) {
		return (
			<TemplateAIEditNotice
				templateName={template.display_name || template.name}
				templateLink={templateLink}
				notReady={{ reason: "experiment_not_enabled", canFix: false }}
			/>
		);
	}
	return chatId ? (
		<TemplateSession
			template={template}
			templateLink={templateLink}
			chatId={chatId}
		/>
	) : (
		<NewTemplateSession template={template} templateLink={templateLink} />
	);
};

const readNotReady = (
	readiness: TemplateWritingReadiness | undefined,
): NotReady | undefined => {
	if (!readiness || readiness.ready || !readiness.reason) {
		return undefined;
	}
	return { reason: readiness.reason, canFix: readiness.can_fix };
};

const NewTemplateSession: React.FC<SessionProps> = ({
	template,
	templateLink,
}) => {
	const queryClient = useQueryClient();
	const [, setSearchParams] = useSearchParams();
	const createMutation = useMutation(createChat(queryClient));
	const readinessQuery = useQuery(templateWritingReadiness(template.id));
	// A session opens from the template's active version, so those are the
	// files to show before the first prompt creates the session.
	const versionQuery = useQuery(templateVersion(template.active_version_id));
	const fileId = versionQuery.data?.job.file_id;
	const filesQuery = useQuery({
		...templateFiles(fileId ?? ""),
		enabled: fileId !== undefined,
	});

	return (
		<TemplateAIEditPageView
			templateName={template.display_name || template.name}
			templateLink={templateLink}
			isLoading={readinessQuery.isLoading}
			loadError={
				readinessQuery.error ??
				versionQuery.error ??
				filesQuery.error ??
				undefined
			}
			isUnavailable={readinessQuery.isLoadingError}
			notReady={readNotReady(readinessQuery.data)}
			accessLost={false}
			baseChanged={false}
			isWritingTurnedOff={false}
			draft={undefined}
			transcript={[]}
			hasOlderMessages={false}
			isBusy={false}
			checkProgress={NO_CHECK_PROGRESS}
			chatError={undefined}
			files={filesQuery.data ?? {}}
			proposal={[]}
			proposalCheck={undefined}
			isSending={createMutation.isPending}
			isResolving={false}
			isStartingCheck={false}
			isPublishing={false}
			sendError={createMutation.error}
			actionError={undefined}
			publishError={undefined}
			onSend={(text, sent) =>
				createMutation.mutate(
					{
						organization_id: template.organization_id,
						template_id: template.id,
						content: [{ type: "text", text }],
					},
					{
						onSuccess: (created) => {
							sent();
							setSearchParams({ [CHAT_PARAM]: created.id }, { replace: true });
						},
					},
				)
			}
			onAccept={() => {}}
			onReject={() => {}}
			onCheck={() => {}}
			onOpenPublish={() => {}}
			onPublish={() => {}}
		/>
	);
};

type TemplateSessionProps = SessionProps & {
	chatId: string;
};

const TemplateSession: React.FC<TemplateSessionProps> = ({
	template,
	templateLink,
	chatId,
}) => {
	const state = useSessionState(chatId);
	const actions = useSessionActions(chatId, template);
	// The draft was opened from the version that was active then.
	const baseChanged =
		state.draft !== undefined &&
		state.draft.base_version_id !== template.active_version_id;
	// A session that is open stays open when the feature is turned off, so
	// the user can still check and publish it. It only takes no prompts.
	const readinessQuery = useQuery(templateWritingReadiness(template.id));

	return (
		<TemplateAIEditPageView
			templateName={template.display_name || template.name}
			templateLink={templateLink}
			baseChanged={baseChanged}
			isWritingTurnedOff={readinessQuery.data?.reason === "disabled"}
			{...state}
			{...actions}
		/>
	);
};

export default TemplateAIEditPage;
