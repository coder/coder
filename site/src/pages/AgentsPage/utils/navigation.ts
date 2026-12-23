import type { ChatAutomation } from "#/api/typesGenerated";

const safeChatIdPattern = /^[A-Za-z0-9._~-]+$/;
const recoverableChatIdPrefixPattern = /^([A-Za-z0-9._~-]+)[?\s]/;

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

export const safeBuildAgentChatPath = ({
	chatId,
}: Readonly<{
	chatId: string;
}>): string | null => {
	const trimmedChatId = chatId.trim();
	if (safeChatIdPattern.test(trimmedChatId)) {
		return buildAgentChatPath({ chatId: trimmedChatId });
	}

	const recoverableChatIdPrefix = trimmedChatId.match(
		recoverableChatIdPrefixPattern,
	)?.[1];
	if (!recoverableChatIdPrefix) {
		return null;
	}

	return buildAgentChatPath({ chatId: recoverableChatIdPrefix });
};

/** Returns the editor URL for an organization-scoped automation. */
export const buildAgentAutomationEditPath = ({
	organization_id,
	id,
}: Pick<ChatAutomation, "id" | "organization_id">) =>
	`/agents/automations/${encodeURIComponent(organization_id)}/${encodeURIComponent(id)}/edit`;
