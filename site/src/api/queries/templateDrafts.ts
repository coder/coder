import type { QueryClient } from "react-query";
import { API } from "#/api/api";
import { isApiError } from "#/api/errors";
import type {
	ChatMessagesResponse,
	PublishTemplateDraftRequest,
	Template,
	TemplateDraft,
} from "#/api/typesGenerated";
import { chatEntityKey } from "./chats";
import { templateByNameKey, templateVersionsQueryKey } from "./templates";

const templateSessionKey = (chatId: string) =>
	[...chatEntityKey(chatId), "templateSession"] as const;

/** The most messages the server returns in one page. */
const MESSAGE_PAGE_LIMIT = 200;

/**
 * The newest messages of a template session, oldest first.
 *
 * The chat's updated_at is part of the key of each session query. It changes
 * when a turn ends, which gives one last fetch after polling stops.
 */
export const templateSessionMessages = (chatId: string, revision: string) => ({
	queryKey: [...templateSessionKey(chatId), "messages", revision] as const,
	queryFn: ({ signal }: { signal: AbortSignal }) =>
		API.experimental.getChatMessages(
			chatId,
			{ limit: MESSAGE_PAGE_LIMIT },
			signal,
		),
	// The server returns a page without a cursor newest first.
	select: (page: ChatMessagesResponse) => ({
		messages: page.messages.toSorted((a, b) => a.id - b.id),
		hasMore: page.has_more,
	}),
});

/** Every read of the draft itself, whatever revision of the chat it was for. */
export const templateDraftKey = (chatId: string) =>
	[...templateSessionKey(chatId), "draft"] as const;

/** What the draft query holds when the user may no longer update the template. */
export const draftAccessLost = "access_lost";

/**
 * The draft of a template session.
 *
 * The server refuses every draft call with 403 once the user may no longer
 * update the template, while the chat stays readable. That answer is kept as
 * data and not as an error, because an error is cleared on each refetch and
 * the page would show the draft again in between.
 */
export const templateDraft = (chatId: string, revision: string) => ({
	queryKey: [...templateDraftKey(chatId), revision] as const,
	queryFn: async ({
		signal,
	}: {
		signal: AbortSignal;
	}): Promise<TemplateDraft | typeof draftAccessLost> => {
		try {
			return await API.experimental.getChatTemplateDraft(chatId, signal);
		} catch (error) {
			if (isApiError(error) && error.response.status === 403) {
				return draftAccessLost;
			}
			throw error;
		}
	},
});

/** Every file of a draft, with the waiting proposal applied. */
export const templateDraftFiles = (chatId: string, revision: string) => ({
	queryKey: [...templateSessionKey(chatId), "files", revision] as const,
	queryFn: ({ signal }: { signal: AbortSignal }) =>
		API.experimental.getChatTemplateDraftFiles(chatId, "current", signal),
});

/** The files that the waiting proposal of a draft changes. */
export const templateDraftProposal = (chatId: string, revision: string) => ({
	queryKey: [...templateSessionKey(chatId), "proposal", revision] as const,
	queryFn: ({ signal }: { signal: AbortSignal }) =>
		API.experimental.getChatTemplateDraftProposal(chatId, signal),
});

/** Accepts or rejects the waiting proposal of a draft. */
export const resolveTemplateDraftProposal = (
	queryClient: QueryClient,
	chatId: string,
) => ({
	mutationFn: (decision: "accept" | "reject") =>
		decision === "accept"
			? API.experimental.acceptChatTemplateDraftProposal(chatId)
			: API.experimental.rejectChatTemplateDraftProposal(chatId),
	// A refused action reads the draft again as well, so a session whose
	// access was lost closes without a reload.
	onSettled: () =>
		queryClient.invalidateQueries({ queryKey: templateSessionKey(chatId) }),
});

/** Starts a check on the accepted files of a draft. */
export const startTemplateDraftCheck = (
	queryClient: QueryClient,
	chatId: string,
) => ({
	mutationFn: () => API.experimental.startChatTemplateDraftCheck(chatId),
	onSettled: () =>
		queryClient.invalidateQueries({ queryKey: templateSessionKey(chatId) }),
});

/** Publishes the checked files of a draft as a template version. */
export const publishTemplateDraft = (
	queryClient: QueryClient,
	chatId: string,
	template: Template,
) => ({
	mutationFn: (req: PublishTemplateDraftRequest) =>
		API.experimental.publishChatTemplateDraft(chatId, req),
	onSettled: () =>
		Promise.all([
			queryClient.invalidateQueries({ queryKey: templateSessionKey(chatId) }),
			queryClient.invalidateQueries({
				queryKey: templateVersionsQueryKey(template.id),
			}),
			// Publishing can change the template's active version.
			queryClient.invalidateQueries({
				queryKey: templateByNameKey(template.organization_name, template.name),
			}),
		]),
});

/** Whether the user can start a template writing session on a template. */
export const templateWritingReadiness = (templateId: string) => ({
	queryKey: ["templateWritingReadiness", templateId] as const,
	queryFn: ({ signal }: { signal: AbortSignal }) =>
		API.experimental.getTemplateWritingReadiness(templateId, signal),
});
