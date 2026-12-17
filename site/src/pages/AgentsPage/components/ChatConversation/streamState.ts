import type * as TypesGen from "#/api/typesGenerated";
import { ACPToolNames } from "../ChatElements/tools/acpToolNames";
import { mergeACPTranscriptDelta } from "../ChatElements/tools/acpTranscript";
import { getRenderToolName } from "../ChatElements/tools/coderMCPToolNames";
import { appendResponseText, appendTextBlock } from "./blockUtils";
import {
	ensureToolBlock,
	getToolResultStatus,
	isHiddenProviderExecutedPart,
	markTextBeforeProviderTool,
	parseToolResultIsError,
} from "./messageParsing";
import { mergeStreamPayload } from "./streamingJson";
import type { MergedTool, RenderBlock, StreamState } from "./types";

let nextFallbackID = 0;

export const createEmptyStreamState = (): StreamState => ({
	blocks: [],
	toolCalls: {},
	toolResults: {},
	sources: [],
});

export const applyMessagePartToStreamState = (
	prev: StreamState | null,
	part: TypesGen.ChatMessagePart,
): StreamState | null => {
	const nextState: StreamState = prev ?? createEmptyStreamState();

	switch (part.type) {
		case "text": {
			const blocks = appendResponseText(
				nextState.blocks,
				part.text,
				part.narration,
			);
			// Keeps a leading whitespace-only delta from creating a non-null
			// state with no blocks, which would end the "starting" phase early.
			if (blocks === nextState.blocks) {
				return prev;
			}
			return { ...nextState, blocks };
		}
		case "reasoning": {
			const blocks = appendTextBlock(nextState.blocks, "thinking", part.text);
			if (blocks === nextState.blocks) {
				return prev;
			}
			return {
				...nextState,
				startedAt: nextState.startedAt ?? part.created_at,
				blocks,
			};
		}
		case "tool-call": {
			// Hidden provider-executed calls render no card.
			if (isHiddenProviderExecutedPart(part)) {
				const blocks = markTextBeforeProviderTool(nextState.blocks);
				const startedAt = nextState.startedAt ?? part.created_at;
				return blocks === nextState.blocks && startedAt === nextState.startedAt
					? prev
					: { ...nextState, startedAt, blocks };
			}
			const existingByName = Object.values(nextState.toolCalls).find(
				(call) => call.name === part.tool_name,
			);
			const toolCallID =
				part.tool_call_id ||
				(existingByName && !existingByName.args ? existingByName.id : null) ||
				`tool-call-${Object.keys(nextState.toolCalls).length + 1}-${++nextFallbackID}`;
			const existing = nextState.toolCalls[toolCallID];
			const nextArgs = mergeStreamPayload(
				existing?.args,
				existing?.argsRaw,
				part.args,
				part.args_delta,
			);

			// Extract model_intent from the incrementally parsed args.
			const merged = nextArgs.value as Record<string, unknown> | undefined;
			const modelIntent =
				typeof merged?.model_intent === "string"
					? merged.model_intent
					: existing?.modelIntent;

			return {
				...nextState,
				startedAt: nextState.startedAt ?? part.created_at,
				blocks: ensureToolBlock(nextState.blocks, toolCallID),
				toolCalls: {
					...nextState.toolCalls,
					[toolCallID]: {
						id: toolCallID,
						name: part.tool_name || existing?.name || "Tool",
						args: nextArgs.value,
						argsRaw: nextArgs.rawText,
						mcpServerConfigId:
							part.mcp_server_config_id || existing?.mcpServerConfigId,
						modelIntent,
						parsedCommands: part.parsed_commands ?? existing?.parsedCommands,
						startedAt: part.created_at ?? existing?.startedAt,
						providerExecuted:
							part.provider_executed ?? existing?.providerExecuted,
						foundPages: existing?.foundPages,
					},
				},
			};
		}
		case "tool-result": {
			// Hidden provider-executed results render no card, but the call
			// they end is a step. Recording it may create an empty state,
			// which still shows the Thinking indicator.
			if (isHiddenProviderExecutedPart(part)) {
				return nextState.providerToolRan
					? nextState
					: { ...nextState, providerToolRan: true };
			}
			const existingByName = Object.values(nextState.toolResults).find(
				(result) => result.name === part.tool_name,
			);
			const existingCallByName = Object.values(nextState.toolCalls).find(
				(call) => call.name === part.tool_name,
			);
			const toolCallID =
				part.tool_call_id ||
				(existingByName && !existingByName.result ? existingByName.id : null) ||
				(existingCallByName && !nextState.toolResults[existingCallByName.id]
					? existingCallByName.id
					: null) ||
				`tool-result-${Object.keys(nextState.toolResults).length + 1}-${++nextFallbackID}`;
			const existing = nextState.toolResults[toolCallID];
			const isFinalResult = part.result !== undefined || Boolean(part.is_error);
			const hasDelta = Boolean(part.result_delta || part.reasoning_delta);
			if (part.result_reset) {
				const toolResults = { ...nextState.toolResults };
				delete toolResults[toolCallID];
				return {
					...nextState,
					startedAt: nextState.startedAt ?? part.created_at,
					blocks: ensureToolBlock(nextState.blocks, toolCallID),
					toolResults,
				};
			}
			if (part.result_delta === "" && !hasDelta && !isFinalResult) {
				return {
					...nextState,
					startedAt: nextState.startedAt ?? part.created_at,
					blocks: ensureToolBlock(nextState.blocks, toolCallID),
				};
			}

			const nextToolName =
				part.tool_name ||
				existing?.name ||
				nextState.toolCalls[toolCallID]?.name ||
				"Tool";
			const nextResult =
				nextToolName === ACPToolNames.WaitAgent &&
				!isFinalResult &&
				typeof part.result_delta === "string"
					? mergeACPTranscriptDelta(
							existing?.result,
							existing?.resultRaw,
							part.result_delta,
						)
					: mergeStreamPayload(
							existing?.result,
							existing?.resultRaw,
							part.result,
							part.result_delta,
						);
			// Reasoning is transient, so the final result drops it.
			const nextReasoning = isFinalResult
				? undefined
				: `${existing?.reasoning ?? ""}${part.reasoning_delta ?? ""}` ||
					undefined;
			const isStreaming = !isFinalResult && (existing?.isStreaming || hasDelta);
			const nextIsError =
				existing?.isError ||
				parseToolResultIsError(nextToolName, part, nextResult.value);

			return {
				...nextState,
				startedAt: nextState.startedAt ?? part.created_at,
				blocks: ensureToolBlock(nextState.blocks, toolCallID),
				toolResults: {
					...nextState.toolResults,
					[toolCallID]: {
						id: toolCallID,
						name: nextToolName,
						result: nextResult.value,
						resultRaw: nextResult.rawText,
						reasoning: nextReasoning,
						isError: nextIsError,
						isMedia: part.is_media || existing?.isMedia,
						isStreaming: isStreaming || undefined,
						mcpServerConfigId:
							part.mcp_server_config_id || existing?.mcpServerConfigId,
					},
				},
			};
		}
		case "file": {
			if (!part.data && !part.file_id) {
				return prev;
			}
			return {
				...nextState,
				blocks: [...nextState.blocks, part],
			};
		}
		case "source": {
			if (!part.url) {
				return prev;
			}
			// A tagged page whose call has not streamed falls through to
			// the source row instead of being dropped.
			const call = part.tool_call_id
				? nextState.toolCalls[part.tool_call_id]
				: undefined;
			if (call) {
				const foundPages = call.foundPages ?? [];
				if (foundPages.some(({ url }) => url === part.url)) {
					return prev;
				}
				return {
					...nextState,
					toolCalls: {
						...nextState.toolCalls,
						[call.id]: {
							...call,
							foundPages: [
								...foundPages,
								{ url: part.url, title: part.title ?? "" },
							],
						},
					},
				};
			}
			const source = { url: part.url, title: part.title || part.url };
			// Still populate the flat list for backward compat.
			if (nextState.sources.some((s) => s.url === part.url)) {
				return prev;
			}
			const newSources = [...nextState.sources, source];
			// Group consecutive sources into a single inline
			// block at the current position in the block list.
			const lastBlock = nextState.blocks[nextState.blocks.length - 1];
			let newBlocks: RenderBlock[];
			if (lastBlock && lastBlock.type === "sources") {
				// Append to existing sources block.
				newBlocks = [...nextState.blocks];
				newBlocks[newBlocks.length - 1] = {
					type: "sources",
					sources: [...lastBlock.sources, source],
				};
			} else {
				newBlocks = [
					...nextState.blocks,
					{ type: "sources", sources: [source] },
				];
			}
			return {
				...nextState,
				sources: newSources,
				blocks: newBlocks,
			};
		}
		// file-reference parts only appear in persisted messages
		// from user input, never via SSE streaming.
		case "file-reference":
		// context-file parts are metadata-only; no streaming
		// render needed.
		case "context-file":
		// skill parts are metadata-only; no streaming render
		// needed.
		case "skill":
		// Hook notices may arrive in durable message events, but not in
		// streaming part deltas.
		case "hook-notice":
		// workspace-file-reference parts only appear in persisted
		// user messages, never via SSE streaming.
		case "workspace-file-reference":
		// skill-invocation parts only appear in persisted user
		// messages, never via SSE streaming.
		case "skill-invocation":
			return prev;
		default: {
			const _exhaustive: never = part;
			return prev;
		}
	}
};

const getStreamToolStatus = (
	result: StreamState["toolResults"][string] | undefined,
): MergedTool["status"] => {
	return result ? getToolResultStatus(result) : "running";
};

export const buildStreamTools = (
	toolCalls: StreamState["toolCalls"] | null | undefined,
	toolResults: StreamState["toolResults"] | null | undefined,
): MergedTool[] => {
	if (!toolCalls) {
		return [];
	}
	const calls = Object.values(toolCalls);
	const seen = new Set<string>();
	const merged: MergedTool[] = [];

	for (const call of calls) {
		seen.add(call.id);
		const result = toolResults?.[call.id];
		const mcpServerConfigId =
			call.mcpServerConfigId || result?.mcpServerConfigId;
		merged.push({
			id: call.id,
			name: getRenderToolName(call.name, mcpServerConfigId),
			args: call.args,
			result: result?.result,
			reasoning: result?.reasoning,
			isError: result?.isError ?? false,
			isMedia: result?.isMedia,
			status: getStreamToolStatus(result),
			mcpServerConfigId,
			modelIntent: call.modelIntent,
			parsedCommands: call.parsedCommands,
			startedAt: call.startedAt,
			providerExecuted: call.providerExecuted,
			foundPages: call.foundPages,
		});
	}

	if (toolResults) {
		for (const result of Object.values(toolResults)) {
			if (!seen.has(result.id)) {
				merged.push({
					id: result.id,
					name: getRenderToolName(result.name, result.mcpServerConfigId),
					result: result.result,
					reasoning: result.reasoning,
					isError: result.isError,
					isMedia: result.isMedia,
					status: getStreamToolStatus(result),
					mcpServerConfigId: result.mcpServerConfigId,
				});
			}
		}
	}

	return merged;
};

/**
 * Removes live tool output whose tool call is durable. The durable call's
 * card renders that output instead (see `MergeToolsOptions.liveToolResults`).
 * Returns null when nothing remains, preventing an empty live row.
 *
 * Takes the store's message map rather than parsed messages so that
 * per-chunk stream updates never invalidate the transcript parse.
 */
export const excludeDurableCallResults = (
	streamState: StreamState,
	messagesByID: ReadonlyMap<number, TypesGen.ChatMessage>,
): StreamState | null => {
	if (!streamState.blocks.some((block) => block.type === "tool")) {
		return streamState;
	}
	const durableCallIDs = new Set<string>();
	for (const message of messagesByID.values()) {
		for (const part of message.content ?? []) {
			if (
				part.type === "tool-call" &&
				part.tool_call_id &&
				!part.provider_executed
			) {
				durableCallIDs.add(part.tool_call_id);
			}
		}
	}
	const blocks = streamState.blocks.filter(
		(block) => block.type !== "tool" || !durableCallIDs.has(block.id),
	);
	if (blocks.length === streamState.blocks.length) {
		return streamState;
	}
	if (blocks.length === 0) {
		return null;
	}
	const withoutDurableCalls = <T>(entries: Record<string, T>) =>
		Object.fromEntries(
			Object.entries(entries).filter(([id]) => !durableCallIDs.has(id)),
		);
	return {
		...streamState,
		blocks,
		toolCalls: withoutDurableCalls(streamState.toolCalls),
		toolResults: withoutDurableCalls(streamState.toolResults),
	};
};
