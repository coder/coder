import { isUUID } from "#/utils/uuid";

export const buildAgentChatPath = ({
	chatId,
}: Readonly<{
	chatId: string;
}>): string => {
	return `/agents/${encodeURIComponent(chatId)}`;
};

export const buildAgentProjectPath = ({
	projectId,
}: Readonly<{
	projectId: string;
}>): string => {
	return `/agents/projects/${encodeURIComponent(projectId)}`;
};

/**
 * The path to the chat that a tool call names, or null unless the ID, or the
 * part of it before a "?" or whitespace, is a UUID.
 */
export const safeBuildAgentChatPath = ({
	chatId,
}: Readonly<{
	chatId: string;
}>): string | null => {
	const [candidateChatId] = chatId.trim().split(/[?\s]/);
	if (!isUUID(candidateChatId)) {
		return null;
	}

	return buildAgentChatPath({ chatId: candidateChatId });
};
