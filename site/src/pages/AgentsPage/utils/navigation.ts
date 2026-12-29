import type { ChatAutomation } from "#/api/typesGenerated";
import { debugWorkspaceBuildSearchParam } from "#/modules/workspaces/workspaceBuildDebugLink";
import { readDeepLinkState } from "./deepLinkState";

const safeChatIdPattern = /^[A-Za-z0-9._~-]+$/;
const recoverableChatIdPrefixPattern = /^([A-Za-z0-9._~-]+)[?\s]/;

/** Search parameter that opens the plain composer on mobile. */
export const newChatSearchParam = "new";
/** Query key that pre-fills a new chat's first message. */
export const promptSearchParam = "prompt";

/** Adds the plain new-chat screen flag while preserving existing search state. */
export const buildNewChatSearch = (search: string): string => {
	const searchParams = new URLSearchParams(search);
	searchParams.set(newChatSearchParam, "1");
	return `?${searchParams.toString()}`;
};

/** Whether this Agents index location should present its new-chat composer. */
export const hasNewChatComposerIntent = (
	search: string,
	state: unknown,
): boolean => {
	const searchParams = new URLSearchParams(search);
	const deepLinkState = readDeepLinkState(state);
	return (
		searchParams.get(newChatSearchParam) === "1" ||
		searchParams.has(promptSearchParam) ||
		searchParams.has(debugWorkspaceBuildSearchParam) ||
		deepLinkState.prompt !== undefined ||
		deepLinkState.debugWorkspaceBuildId !== undefined
	);
};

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
