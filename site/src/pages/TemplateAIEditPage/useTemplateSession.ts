import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { chat, chatEntityKey, createChatMessage } from "#/api/queries/chats";
import {
	draftAccessLost,
	publishTemplateDraft,
	resolveTemplateDraftProposal,
	startTemplateDraftCheck,
	templateDraft,
	templateDraftFiles,
	templateDraftKey,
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
	type ChatFailure,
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

type DraftAnswer = TemplateDraft | typeof draftAccessLost | undefined;

const pollDraft = (isBusy: boolean, draft: DraftAnswer) => {
	if (draft === draftAccessLost) {
		return false;
	}
	return isBusy || draft?.last_check?.status === "running"
		? POLL_INTERVAL_MS
		: false;
};

const readChatError = (current: Chat | undefined): ChatFailure | undefined => {
	if (current?.status !== "error") {
		return undefined;
	}
	const error = current.last_error;
	return {
		message: error?.message || "Unknown error",
		kind: error?.kind,
	};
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
	const accessLost = draftQuery.data === draftAccessLost;
	const draft =
		draftQuery.data === draftAccessLost ? undefined : draftQuery.data;
	const filesQuery = useQuery({
		...templateDraftFiles(chatId, revision),
		...live,
		// The files are closed to a user who lost access to the template.
		enabled: !accessLost,
	});
	const proposalQuery = useQuery({
		...templateDraftProposal(chatId, revision),
		...live,
		enabled: draft?.has_proposal === true,
	});
	return {
		chatQuery,
		messagesQuery,
		draftQuery,
		filesQuery,
		proposalQuery,
		isBusy,
		accessLost,
		draft,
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
		accessLost,
		draft,
	} = useSessionQueries(chatId);
	const hasProposal = draft?.has_proposal === true;
	const page = messagesQuery.data;
	const messages = page?.messages ?? [];
	const sessionError = firstError(
		chatQuery.error,
		messagesQuery.error,
		draftQuery.error,
		// The files are refused for the same reason the draft is, and the page
		// already says that reason in its own notice.
		accessLost ? undefined : filesQuery.error,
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
		accessLost,
		draft,
		transcript: buildTranscript(messages),
		hasOlderMessages: page?.hasMore ?? false,
		isBusy,
		checkProgress: readCheckProgress(messages),
		chatError: readChatError(chatQuery.data),
		files: filesQuery.data?.files ?? NO_FILES,
		proposal: readProposal(draft, proposalQuery.data),
		proposalCheck: hasProposal ? draft?.proposal_check : undefined,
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
		onOpenPublish: () => {
			publishMutation.reset();
			// Another user may have made a different version active since this
			// page read the draft, which the dialog warns about.
			void queryClient.invalidateQueries({
				queryKey: templateDraftKey(chatId),
			});
		},
		onPublish: (request: PublishTemplateDraftRequest, published: () => void) =>
			publishMutation.mutate(request, { onSuccess: published }),
		onSend: (text: string, sent: () => void) => {
			resetActionErrors();
			sendMutation.mutate(
				{ content: [{ type: "text", text }] },
				{
					onSuccess: sent,
					// A refusal can mean the feature was turned off or the user
					// lost the template since the page loaded, so the page reads
					// the readiness and the session again.
					onError: () =>
						Promise.all([
							queryClient.invalidateQueries({
								queryKey: templateWritingReadiness(template.id).queryKey,
							}),
							queryClient.invalidateQueries({
								queryKey: chatEntityKey(chatId),
							}),
						]),
				},
			);
		},
		onAccept: () => resolve("accept"),
		onReject: () => resolve("reject"),
	};
};
