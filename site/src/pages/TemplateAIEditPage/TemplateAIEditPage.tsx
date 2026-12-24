import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { useParams, useSearchParams } from "react-router";
import { chat, createChat, createChatMessage } from "#/api/queries/chats";
import {
	resolveTemplateDraftProposal,
	templateDraft,
	templateDraftProposal,
	templateSessionMessages,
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

	return (
		<TemplateAIEditPageView
			templateName={template.display_name || template.name}
			templateLink={templateLink}
			isLoading={false}
			loadError={undefined}
			isUnavailable={false}
			transcript={[]}
			hasOlderMessages={false}
			isBusy={false}
			checkProgress={{ failedChecks: 0, stopped: false, lastError: "" }}
			chatError={undefined}
			proposal={[]}
			isSending={createMutation.isPending}
			isResolving={false}
			actionError={createMutation.error}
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
		refetchInterval,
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
	const resolve = (decision: "accept" | "reject") => {
		sendMutation.reset();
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
			actionError={sendMutation.error ?? resolveMutation.error}
			onSend={(text, sent) => {
				resolveMutation.reset();
				sendMutation.mutate(
					{ content: [{ type: "text", text }] },
					{ onSuccess: sent },
				);
			}}
			onAccept={() => resolve("accept")}
			onReject={() => resolve("reject")}
		/>
	);
};

export default TemplateAIEditPage;
