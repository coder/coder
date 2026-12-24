import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { useParams, useSearchParams } from "react-router";
import { chat, createChat, createChatMessage } from "#/api/queries/chats";
import {
	publishTemplateDraft,
	resolveTemplateDraftProposal,
	startTemplateDraftCheck,
	templateDraft,
	templateDraftProposal,
	templateSessionMessages,
	templateWritingReadiness,
} from "#/api/queries/templateDrafts";
import { templateByName } from "#/api/queries/templates";
import type { Template } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import { TemplateAIEditPageView } from "./TemplateAIEditPageView";
import {
	buildTranscript,
	isChatBusy,
	readCheckProgress,
} from "./templateSession";

const POLL_INTERVAL_MS = 1500;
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

const NewTemplateSession: React.FC<SessionProps> = ({
	template,
	templateLink,
}) => {
	const queryClient = useQueryClient();
	const [, setSearchParams] = useSearchParams();
	const createMutation = useMutation(createChat(queryClient));
	const readinessQuery = useQuery(templateWritingReadiness(template.id));
	const readiness = readinessQuery.data;

	return (
		<TemplateAIEditPageView
			templateName={template.display_name || template.name}
			templateLink={templateLink}
			isLoading={readinessQuery.isLoading}
			loadError={readinessQuery.error}
			isUnavailable={readinessQuery.isLoadingError}
			notReady={
				readiness && !readiness.ready && readiness.reason
					? { reason: readiness.reason, canFix: readiness.can_fix }
					: undefined
			}
			draft={undefined}
			transcript={[]}
			hasOlderMessages={false}
			isBusy={false}
			checkProgress={{ failedChecks: 0, stopped: false, lastError: "" }}
			chatError={undefined}
			proposal={[]}
			isSending={createMutation.isPending}
			isResolving={false}
			isStartingCheck={false}
			isPublishing={false}
			actionError={createMutation.error}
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
	const queryClient = useQueryClient();
	const chatQuery = useQuery({
		...chat(chatId),
		refetchInterval: (query) =>
			isChatBusy(query.state.data?.status) ? POLL_INTERVAL_MS : false,
	});
	const isBusy = isChatBusy(chatQuery.data?.status);
	const revision = chatQuery.data?.updated_at ?? "";
	// Messages do not change the chat's updated_at, so these poll while a turn
	// runs. The revision in their keys fetches them once more when it ends.
	const refetchInterval = isBusy ? POLL_INTERVAL_MS : false;
	const messagesQuery = useQuery({
		...templateSessionMessages(chatId, revision),
		enabled: chatQuery.isSuccess,
		refetchInterval,
		placeholderData: keepPreviousData,
	});
	const draftQuery = useQuery({
		...templateDraft(chatId, revision),
		enabled: chatQuery.isSuccess,
		// A check the user started runs with no turn, so it is polled as well.
		refetchInterval: (query) =>
			isBusy || query.state.data?.last_check?.status === "running"
				? POLL_INTERVAL_MS
				: false,
		placeholderData: keepPreviousData,
	});
	const proposalQuery = useQuery({
		...templateDraftProposal(chatId, revision),
		enabled: draftQuery.data?.has_proposal === true,
		refetchInterval,
		placeholderData: keepPreviousData,
	});

	const sendMutation = useMutation(createChatMessage(queryClient, chatId));
	const resolveMutation = useMutation(
		resolveTemplateDraftProposal(queryClient, chatId),
	);
	const checkMutation = useMutation(
		startTemplateDraftCheck(queryClient, chatId),
	);
	const publishMutation = useMutation(
		publishTemplateDraft(queryClient, chatId, template),
	);
	// Only the error of the newest action is shown.
	const resetActionErrors = () => {
		sendMutation.reset();
		resolveMutation.reset();
		checkMutation.reset();
	};
	const resolve = (decision: "accept" | "reject") => {
		resetActionErrors();
		resolveMutation.mutate(decision);
	};

	const messages = messagesQuery.data?.messages ?? [];
	const lastError = chatQuery.data?.last_error;
	const loadError =
		chatQuery.error ??
		messagesQuery.error ??
		draftQuery.error ??
		proposalQuery.error;

	return (
		<TemplateAIEditPageView
			templateName={template.display_name || template.name}
			templateLink={templateLink}
			isLoading={!messagesQuery.data}
			loadError={loadError}
			isUnavailable={
				!messagesQuery.data &&
				Boolean(chatQuery.error ?? messagesQuery.error ?? draftQuery.error)
			}
			notReady={undefined}
			draft={draftQuery.data}
			transcript={buildTranscript(messages)}
			hasOlderMessages={messagesQuery.data?.hasMore ?? false}
			isBusy={isBusy}
			checkProgress={readCheckProgress(messages)}
			chatError={
				chatQuery.data?.status === "error"
					? (lastError?.detail ?? lastError?.message ?? "Unknown error")
					: undefined
			}
			proposal={
				draftQuery.data?.has_proposal ? (proposalQuery.data?.files ?? []) : []
			}
			isSending={sendMutation.isPending}
			isResolving={resolveMutation.isPending}
			isStartingCheck={checkMutation.isPending}
			isPublishing={publishMutation.isPending}
			actionError={
				sendMutation.error ?? resolveMutation.error ?? checkMutation.error
			}
			publishError={publishMutation.error}
			onSend={(text, sent) => {
				resetActionErrors();
				sendMutation.mutate(
					{ content: [{ type: "text", text }] },
					{ onSuccess: sent },
				);
			}}
			onAccept={() => resolve("accept")}
			onReject={() => resolve("reject")}
			onCheck={() => {
				resetActionErrors();
				checkMutation.mutate();
			}}
			onOpenPublish={() => publishMutation.reset()}
			onPublish={(request, published) =>
				publishMutation.mutate(request, { onSuccess: published })
			}
		/>
	);
};

export default TemplateAIEditPage;
