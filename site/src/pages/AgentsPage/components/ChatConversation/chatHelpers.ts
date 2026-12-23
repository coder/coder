import type * as TypesGen from "#/api/typesGenerated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { findWorkspaceAgent } from "#/utils/workspace";
import type { AgentContextUsage } from "../AgentChatInput";
import { asNumber, asString } from "../ChatElements/runtimeTypeUtils";
import { parseArgs } from "../ChatElements/tools/utils";
import { asNonEmptyString } from "./blockUtils";
import { isPendingRowID } from "./chatStore";

export const extractContextUsageFromMessage = (
	message: TypesGen.ChatMessage,
): AgentContextUsage | null => {
	const usage = message.usage;
	if (!usage) {
		return null;
	}

	const inputTokens = usage.input_tokens;
	const outputTokens = usage.output_tokens;
	const reasoningTokens = usage.reasoning_tokens;
	const cacheCreationTokens = usage.cache_creation_tokens;
	const cacheReadTokens = usage.cache_read_tokens;
	const contextLimitTokens = usage.context_limit;

	// reasoning_tokens is not added: every provider on the chat path
	// counts it inside output_tokens. The sum still reads high by this
	// step's reasoning when the next request drops it (CODAGT-1350).
	const components = [
		inputTokens,
		outputTokens,
		cacheReadTokens,
		cacheCreationTokens,
	].filter((value): value is number => value !== undefined);
	const usedTokens =
		components.length > 0
			? components.reduce((total, value) => total + value, 0)
			: undefined;

	return {
		usedTokens,
		contextLimitTokens,
		inputTokens,
		outputTokens,
		cacheReadTokens,
		cacheCreationTokens,
		reasoningTokens,
	};
};

/** Tools that replace earlier messages in the chat's context. */
export const CONTEXT_BOUNDARY_TOOLS: ReadonlySet<string> = new Set([
	"chat_summarized",
	"chat_cleared",
]);

const findContextBoundary = (message: TypesGen.ChatMessage) =>
	message.content?.find(
		(part) =>
			(part.type === "tool-call" || part.type === "tool-result") &&
			part.tool_name !== undefined &&
			CONTEXT_BOUNDARY_TOOLS.has(part.tool_name),
	);

/**
 * Returns a reason to disable compaction, or `undefined` to allow an attempt.
 * An older page can contain a reply unless a summary or clear cuts it off.
 */
export const getCompactDisabledReason = ({
	chatStatus,
	isBusy,
	messages,
	hasMoreMessages,
}: {
	chatStatus: TypesGen.ChatStatus;
	isBusy: boolean;
	messages: readonly TypesGen.ChatMessage[];
	hasMoreMessages: boolean;
}): string | undefined => {
	if (chatStatus === "paused") {
		return "Finish editing the queued message first.";
	}
	if (chatStatus === "requires_action") {
		return "Waiting for a tool result.";
	}
	const statusAllowsCompaction =
		chatStatus === "waiting" || chatStatus === "error";
	// A send can finish before the stream confirms its pending message.
	const latest = messages.at(-1);
	if (
		isBusy ||
		!statusAllowsCompaction ||
		(latest && isPendingRowID(latest.id))
	) {
		return "Wait until the chat is idle.";
	}
	const noReplies = "No new replies to summarize.";
	for (let i = messages.length - 1; i >= 0; i--) {
		const message = messages[i];
		if (findContextBoundary(message)) {
			return noReplies;
		}
		if (message.role === "assistant") {
			return undefined;
		}
	}
	return hasMoreMessages ? undefined : noReplies;
};

export const getLatestContextUsage = (
	messages: readonly TypesGen.ChatMessage[],
	activeContextLimit?: number,
): AgentContextUsage | null => {
	for (const message of messages.toReversed()) {
		const contextBoundary = findContextBoundary(message);
		if (contextBoundary) {
			if (
				contextBoundary.type !== "tool-result" ||
				contextBoundary.tool_name !== "chat_summarized" ||
				contextBoundary.is_error
			) {
				return null;
			}
			const result = parseArgs(contextBoundary.result);
			const usedTokens = asNumber(result?.estimated_context_tokens);
			const contextLimitTokens = asNumber(
				activeContextLimit ?? result?.context_limit_tokens,
			);
			if (
				usedTokens === undefined ||
				!Number.isSafeInteger(usedTokens) ||
				usedTokens <= 0 ||
				contextLimitTokens === undefined ||
				contextLimitTokens <= 0
			) {
				return null;
			}
			return { usedTokens, contextLimitTokens, estimated: true };
		}

		const usage = extractContextUsageFromMessage(message);
		if (usage) {
			return usage;
		}
	}
	return null;
};

export const getParentChatID = (
	chat: TypesGen.Chat | undefined,
): string | undefined => {
	return asNonEmptyString(chat?.parent_chat_id);
};

/**
 * Identifies the chat tree that AI Gateway cost is aggregated over, matching
 * the server's COALESCE(root_chat_id, parent_chat_id) precedence. Both columns
 * are ON DELETE SET NULL, so deleting a root leaves descendants with only a
 * parent. Cost readers and cost invalidators must agree, or a mounted cost
 * goes stale.
 */
export const getChatCostTreeID = (
	chat: TypesGen.Chat | undefined,
): string | undefined =>
	asNonEmptyString(chat?.root_chat_id) ??
	asNonEmptyString(chat?.parent_chat_id) ??
	asNonEmptyString(chat?.id);

export const resolveModelFromChatConfig = (
	modelConfig: unknown,
	modelOptions: readonly ModelSelectorOption[],
): string => {
	if (modelOptions.length === 0) {
		return "";
	}

	if (!modelConfig || typeof modelConfig !== "object") {
		return modelOptions[0]?.id ?? "";
	}

	const typedModelConfig = modelConfig as Record<string, unknown>;
	const model = asString(typedModelConfig.model);

	if (model) {
		const match = modelOptions.find((option) => option.id === model);
		if (match) {
			return match.id;
		}
	}

	return modelOptions[0]?.id ?? "";
};

export const getWorkspaceAgent = (
	workspace: TypesGen.Workspace | undefined,
	workspaceAgentId: string | undefined,
): TypesGen.WorkspaceAgent | undefined => {
	return workspace && workspaceAgentId
		? findWorkspaceAgent(workspace, workspaceAgentId)
		: undefined;
};
