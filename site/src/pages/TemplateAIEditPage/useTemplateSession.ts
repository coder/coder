import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { chat, createChatMessage } from "#/api/queries/chats";
import {
	draftAccessLost,
	publishTemplateDraft,
	resolveTemplateDraftProposal,
	startTemplateDraftCheck,
	templateDraft,
	templateDraftProposal,
	templateSessionMessages,
} from "#/api/queries/templateDrafts";
import { templateByNameKey } from "#/api/queries/templates";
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

const NO_FILES: readonly TemplateDraftFileDiff[] = [];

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
		detail: error?.detail,
	};
};

const readProposal = (
	draft: TemplateDraft | undefined,
	diff: TemplateDraftDiff | undefined,
): readonly TemplateDraftFileDiff[] => {
	if (!draft?.has_proposal) {
		return NO_FILES;
	}
	return diff?.files ?? NO_FILES;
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
	const proposalQuery = useQuery({
		...templateDraftProposal(chatId, revision),
		...live,
		enabled: draft?.has_proposal === true,
	});
	return {
		chatQuery,
		messagesQuery,
		draftQuery,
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
		proposalQuery,
		isBusy,
		accessLost,
		draft,
	} = useSessionQueries(chatId);
	const page = messagesQuery.data;
	const messages = page?.messages ?? [];
	const sessionError = firstError(
		chatQuery.error,
		messagesQuery.error,
		draftQuery.error,
	);

	return {
		isLoading: page === undefined,
		loadError: firstError(sessionError, proposalQuery.error),
		isUnavailable: page === undefined && Boolean(sessionError),
		notReady: undefined,
		accessLost,
		draft,
		transcript: buildTranscript(messages),
		hasOlderMessages: page?.hasMore ?? false,
		isBusy,
		checkProgress: readCheckProgress(messages),
		chatError: readChatError(chatQuery.data),
		proposal: readProposal(draft, proposalQuery.data),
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
		actionError: firstError(
			sendMutation.error,
			resolveMutation.error,
			checkMutation.error,
		),
		publishError: publishMutation.error,
		onCheck: () => {
			resetActionErrors();
			checkMutation.mutate();
		},
		onOpenPublish: () => {
			publishMutation.reset();
			// Another user may have made a different version active since this
			// page read the template, which the dialog warns about.
			void queryClient.invalidateQueries({
				queryKey: templateByNameKey(template.organization_name, template.name),
			});
		},
		onPublish: (request: PublishTemplateDraftRequest, published: () => void) =>
			publishMutation.mutate(request, { onSuccess: published }),
		onSend: (text: string, sent: () => void) => {
			resetActionErrors();
			sendMutation.mutate(
				{ content: [{ type: "text", text }] },
				{ onSuccess: sent },
			);
		},
		onAccept: () => resolve("accept"),
		onReject: () => resolve("reject"),
	};
};
