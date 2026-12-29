import type { QueryClient } from "react-query";
import { API } from "#/api/api";
import type {
	ChatMessagesResponse,
	PublishTemplateDraftRequest,
	Template,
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

/** The draft of a template session. */
export const templateDraft = (chatId: string, revision: string) => ({
	queryKey: [...templateSessionKey(chatId), "draft", revision] as const,
	queryFn: ({ signal }: { signal: AbortSignal }) =>
		API.experimental.getChatTemplateDraft(chatId, signal),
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
	onSuccess: () =>
		queryClient.invalidateQueries({ queryKey: templateSessionKey(chatId) }),
});

/** Starts a check on the accepted files of a draft. */
export const startTemplateDraftCheck = (
	queryClient: QueryClient,
	chatId: string,
) => ({
	mutationFn: () => API.experimental.startChatTemplateDraftCheck(chatId),
	onSuccess: () =>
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
	onSuccess: () =>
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
