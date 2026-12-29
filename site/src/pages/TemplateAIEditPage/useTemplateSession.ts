import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { chat, createChatMessage } from "#/api/queries/chats";
import {
	publishTemplateDraft,
	resolveTemplateDraftProposal,
	startTemplateDraftCheck,
	templateDraft,
	templateDraftFiles,
	templateDraftProposal,
	templateSessionMessages,
	templateWritingReadiness,
} from "#/api/queries/templateDrafts";
import type {
	Chat,
	PublishTemplateDraftRequest,
	Template,
	TemplateDraft,
	TemplateDraftDiff,
	TemplateDraftFileDiff,
} from "#/api/typesGenerated";
import {
	buildTranscript,
	isChatBusy,
	readCheckProgress,
} from "./templateSession";

const POLL_INTERVAL_MS = 1500;

const NO_CHANGES: readonly TemplateDraftFileDiff[] = [];
const NO_FILES: Readonly<Record<string, string>> = {};

/** The first error of several queries or mutations, in the order given. */
const firstError = (...errors: unknown[]): unknown =>
	errors.find((error) => error !== null && error !== undefined);

const pollWhileBusy = (query: { state: { data?: Chat } }) =>
	isChatBusy(query.state.data?.status) ? POLL_INTERVAL_MS : false;

const pollDraft = (isBusy: boolean, draft: TemplateDraft | undefined) =>
	isBusy || draft?.last_check?.status === "running" ? POLL_INTERVAL_MS : false;

const readChatError = (current: Chat | undefined): string | undefined => {
	if (current?.status !== "error") {
		return undefined;
	}
	const error = current.last_error;
	return error?.detail ?? error?.message ?? "Unknown error";
};

const readProposal = (
	draft: TemplateDraft | undefined,
	diff: TemplateDraftDiff | undefined,
): readonly TemplateDraftFileDiff[] => {
	if (!draft?.has_proposal) {
		return NO_CHANGES;
	}
	return diff?.files ?? NO_CHANGES;
};

const useSessionQueries = (chatId: string) => {
	const chatQuery = useQuery({
		...chat(chatId),
		refetchInterval: pollWhileBusy,
	});
	const isBusy = isChatBusy(chatQuery.data?.status);
	const revision = chatQuery.data?.updated_at ?? "";
	// Messages do not change the chat's updated_at, so these poll while a turn
	// runs. The revision in their keys fetches them once more when it ends.
	const live = {
		enabled: chatQuery.isSuccess,
		refetchInterval: isBusy ? POLL_INTERVAL_MS : false,
		placeholderData: keepPreviousData,
	} as const;
	const messagesQuery = useQuery({
		...templateSessionMessages(chatId, revision),
		...live,
	});
	const draftQuery = useQuery({
		...templateDraft(chatId, revision),
		...live,
		// A check the user started runs with no turn, so it is polled as well.
		refetchInterval: (query) => pollDraft(isBusy, query.state.data),
	});
	const filesQuery = useQuery({
		...templateDraftFiles(chatId, revision),
		...live,
	});
	const proposalQuery = useQuery({
		...templateDraftProposal(chatId, revision),
		...live,
		enabled: draftQuery.data?.has_proposal === true,
	});
	return {
		chatQuery,
		messagesQuery,
		draftQuery,
		filesQuery,
		proposalQuery,
		isBusy,
	};
};

/** What the server knows about a template session, as the page shows it. */
export const useSessionState = (chatId: string) => {
	const {
		chatQuery,
		messagesQuery,
		draftQuery,
		filesQuery,
		proposalQuery,
		isBusy,
	} = useSessionQueries(chatId);
	const hasProposal = draftQuery.data?.has_proposal === true;
	const page = messagesQuery.data;
	const messages = page?.messages ?? [];
	const sessionError = firstError(
		chatQuery.error,
		messagesQuery.error,
		draftQuery.error,
		filesQuery.error,
	);

	return {
		isLoading: page === undefined,
		// The proposal query stops when the proposal is accepted or rejected,
		// and react-query keeps the error of its last fetch. That error is
		// about a proposal that no longer waits, so it is not shown.
		loadError: firstError(
			sessionError,
			hasProposal ? proposalQuery.error : undefined,
		),
		isUnavailable: page === undefined && Boolean(sessionError),
		notReady: undefined,
		draft: draftQuery.data,
		transcript: buildTranscript(messages),
		hasOlderMessages: page?.hasMore ?? false,
		isBusy,
		checkProgress: readCheckProgress(messages),
		chatError: readChatError(chatQuery.data),
		files: filesQuery.data?.files ?? NO_FILES,
		proposal: readProposal(draftQuery.data, proposalQuery.data),
		proposalCheck: hasProposal ? draftQuery.data?.proposal_check : undefined,
	};
};

/** What the user can do in a template session. */
export const useSessionActions = (chatId: string, template: Template) => {
	const queryClient = useQueryClient();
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

	return {
		isSending: sendMutation.isPending,
		isResolving: resolveMutation.isPending,
		isStartingCheck: checkMutation.isPending,
		isPublishing: publishMutation.isPending,
		sendError: sendMutation.error,
		actionError: firstError(resolveMutation.error, checkMutation.error),
		publishError: publishMutation.error,
		onCheck: () => {
			resetActionErrors();
			checkMutation.mutate();
		},
		onOpenPublish: () => publishMutation.reset(),
		onPublish: (request: PublishTemplateDraftRequest, published: () => void) =>
			publishMutation.mutate(request, { onSuccess: published }),
		onSend: (text: string, sent: () => void) => {
			resetActionErrors();
			sendMutation.mutate(
				{ content: [{ type: "text", text }] },
				{
					onSuccess: sent,
					// A refusal can mean the feature was turned off since the
					// page loaded, so the page asks again whether it is.
					onError: () =>
						queryClient.invalidateQueries({
							queryKey: templateWritingReadiness(template.id).queryKey,
						}),
				},
			);
		},
		onAccept: () => resolve("accept"),
		onReject: () => resolve("reject"),
	};
};
