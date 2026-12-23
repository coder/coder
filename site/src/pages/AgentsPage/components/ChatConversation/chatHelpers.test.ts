import { describe, expect, it } from "vitest";
import type * as TypesGen from "#/api/typesGenerated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import {
	MockChatCompactionMessage,
	MockChatMessage,
} from "#/testHelpers/chatEntities";
import {
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceResource,
} from "#/testHelpers/entities";
import {
	extractContextUsageFromMessage,
	getCompactDisabledReason,
	getLatestContextUsage,
	getParentChatID,
	getWorkspaceAgent,
	resolveModelFromChatConfig,
} from "./chatHelpers";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

const buildOption = (
	id: string,
	provider: string,
	model: string,
): ModelSelectorOption => ({
	id,
	provider,
	model,
	displayName: `${provider}/${model}`,
});

// ---------------------------------------------------------------------------
// extractContextUsageFromMessage
// ---------------------------------------------------------------------------

describe("extractContextUsageFromMessage", () => {
	it("returns null when the message has no usage fields", () => {
		expect(extractContextUsageFromMessage(MockChatMessage)).toBeNull();
	});

	it("returns usage when input_tokens is present", () => {
		const msg = { ...MockChatMessage, usage: { input_tokens: 100 } };
		const result = extractContextUsageFromMessage(msg);
		expect(result).not.toBeNull();
		expect(result!.inputTokens).toBe(100);
		expect(result!.usedTokens).toBe(100);
	});

	it("returns usage when output_tokens is present", () => {
		const msg = { ...MockChatMessage, usage: { output_tokens: 50 } };
		const result = extractContextUsageFromMessage(msg);
		expect(result).not.toBeNull();
		expect(result!.outputTokens).toBe(50);
		expect(result!.usedTokens).toBe(50);
	});

	it.each<{
		shape: string;
		usage: TypesGen.ChatMessageUsage;
		usedTokens: number;
	}>([
		// Usage values recorded from real provider responses.
		{
			shape: "reasoning inside output",
			usage: {
				input_tokens: 110,
				output_tokens: 334,
				reasoning_tokens: 256,
				cache_read_tokens: 5632,
			},
			usedTokens: 110 + 334 + 5632,
		},
		{
			shape: "cache creation present",
			usage: {
				input_tokens: 3,
				output_tokens: 120,
				cache_read_tokens: 7736,
				cache_creation_tokens: 129,
			},
			usedTokens: 3 + 120 + 7736 + 129,
		},
		{
			shape: "no cache fields",
			usage: { input_tokens: 4220, output_tokens: 41 },
			usedTokens: 4220 + 41,
		},
	])(
		"sums input, output and cache tokens with $shape",
		({ usage, usedTokens }) => {
			const result = extractContextUsageFromMessage({
				...MockChatMessage,
				usage,
			});
			expect(result?.usedTokens).toBe(usedTokens);
			expect(result?.inputTokens).toBe(usage.input_tokens);
			expect(result?.outputTokens).toBe(usage.output_tokens);
			expect(result?.reasoningTokens).toBe(usage.reasoning_tokens);
			expect(result?.cacheReadTokens).toBe(usage.cache_read_tokens);
			expect(result?.cacheCreationTokens).toBe(usage.cache_creation_tokens);
		},
	);

	it("does not count reasoning tokens reported alone", () => {
		const result = extractContextUsageFromMessage({
			...MockChatMessage,
			usage: { reasoning_tokens: 256, context_limit: 128000 },
		});
		expect(result?.usedTokens).toBeUndefined();
		expect(result?.reasoningTokens).toBe(256);
	});

	it("includes contextLimitTokens when context_limit is set", () => {
		const msg = { ...MockChatMessage, usage: { context_limit: 128000 } };
		const result = extractContextUsageFromMessage(msg);
		expect(result).not.toBeNull();
		expect(result!.contextLimitTokens).toBe(128000);
	});

	it("returns usage with only contextLimitTokens and no usedTokens", () => {
		const msg = { ...MockChatMessage, usage: { context_limit: 4096 } };
		const result = extractContextUsageFromMessage(msg);
		expect(result).not.toBeNull();
		expect(result!.usedTokens).toBeUndefined();
		expect(result!.contextLimitTokens).toBe(4096);
	});
});

describe("getCompactDisabledReason", () => {
	const mockReply: TypesGen.ChatMessage = {
		...MockChatMessage,
		id: 2,
		role: "assistant",
	};

	it.each<[TypesGen.ChatStatus, string]>([
		["paused", "Finish editing the queued message first."],
		["requires_action", "Waiting for a tool result."],
	])("uses the %s reason even when the chat is busy", (chatStatus, reason) => {
		expect(
			getCompactDisabledReason({
				chatStatus,
				isBusy: true,
				messages: [mockReply],
				hasMoreMessages: false,
			}),
		).toBe(reason);
	});

	it("allows compaction when a reply follows the summary", () => {
		expect(
			getCompactDisabledReason({
				chatStatus: "waiting",
				isBusy: false,
				messages: [MockChatCompactionMessage, { ...mockReply, id: 4 }],
				hasMoreMessages: false,
			}),
		).toBeUndefined();
	});

	it("does not compact across a visible context clear even with older pages", () => {
		expect(
			getCompactDisabledReason({
				chatStatus: "error",
				isBusy: false,
				messages: [
					mockReply,
					{
						...mockReply,
						id: 3,
						content: [{ type: "tool-call", tool_name: "chat_cleared" }],
					},
				],
				hasMoreMessages: true,
			}),
		).toBe("No new replies to summarize.");
	});

	it.each([
		{
			name: "waits for the stream to confirm a pending send after the request settles",
			messages: [
				mockReply,
				{ ...MockChatMessage, id: Number.MAX_SAFE_INTEGER },
			],
			hasMoreMessages: false,
			reason: "Wait until the chat is idle.",
		},
		{
			name: "disables compaction when the full history has no reply",
			messages: [MockChatMessage],
			hasMoreMessages: false,
			reason: "No new replies to summarize.",
		},
		{
			name: "allows compaction when a reply may be on an older page",
			messages: [MockChatMessage],
			hasMoreMessages: true,
			reason: undefined,
		},
	])("$name", ({ messages, hasMoreMessages, reason }) => {
		expect(
			getCompactDisabledReason({
				chatStatus: "waiting",
				isBusy: false,
				messages,
				hasMoreMessages,
			}),
		).toBe(reason);
	});
});

// ---------------------------------------------------------------------------
// getLatestContextUsage
// ---------------------------------------------------------------------------

describe("getLatestContextUsage", () => {
	const compactionSummaryMessage: TypesGen.ChatMessage = {
		...MockChatMessage,
		id: 2,
		role: "tool",
		content: [{ type: "tool-result", tool_name: "chat_summarized" }],
	};

	it("uses the compacted estimate from persisted messages", () => {
		const messages: TypesGen.ChatMessage[] = [
			{ ...MockChatMessage, id: 1, usage: { input_tokens: 90000 } },
			MockChatCompactionMessage,
		];
		expect(getLatestContextUsage(messages)).toEqual({
			usedTokens: 12000,
			contextLimitTokens: 100000,
			estimated: true,
		});
		expect(getLatestContextUsage(messages, 200000)).toEqual({
			usedTokens: 12000,
			contextLimitTokens: 200000,
			estimated: true,
		});
	});

	it("replaces the estimate with newer measured usage", () => {
		const result = getLatestContextUsage(
			[
				MockChatCompactionMessage,
				{
					...MockChatMessage,
					id: 4,
					usage: { input_tokens: 15000, context_limit: 200000 },
				},
			],
			100000,
		);
		expect(result?.usedTokens).toBe(15000);
		expect(result?.contextLimitTokens).toBe(200000);
		expect(result?.estimated).toBeUndefined();
	});

	it.each([
		undefined,
		null,
		[],
		{},
		{ estimated_context_tokens: 0, context_limit_tokens: 100000 },
		{ estimated_context_tokens: -1, context_limit_tokens: 100000 },
		{ estimated_context_tokens: 1.5, context_limit_tokens: 100000 },
		{ estimated_context_tokens: "12000", context_limit_tokens: 100000 },
		{ estimated_context_tokens: 12000, context_limit_tokens: 0 },
		{ estimated_context_tokens: 12000 },
	])(
		"does not reuse pre-compaction usage for invalid metadata %j",
		(result) => {
			const message: TypesGen.ChatMessage = {
				...MockChatCompactionMessage,
				content: [
					{ type: "tool-result", tool_name: "chat_summarized", result },
				],
			};
			expect(
				getLatestContextUsage([
					{ ...MockChatMessage, usage: { input_tokens: 90000 } },
					message,
				]),
			).toBeNull();
		},
	);

	it.each<TypesGen.ChatMessagePart>([
		{ type: "tool-call", tool_name: "chat_summarized" },
		{
			type: "tool-result",
			tool_name: "chat_summarized",
			is_error: true,
			result: MockChatCompactionMessage.content?.find(
				(part) => part.type === "tool-result",
			)?.result,
		},
		{ type: "tool-call", tool_name: "chat_cleared" },
	])("stops at a boundary without successful summary metadata: %j", (part) => {
		expect(
			getLatestContextUsage([
				MockChatCompactionMessage,
				{ ...MockChatMessage, content: [part] },
			]),
		).toBeNull();
	});

	it("has no usage for an empty chat", () => {
		expect(getLatestContextUsage([], 200000)).toBeNull();
	});

	it("returns usage from the newest usage-bearing message", () => {
		const messages = [
			{ ...MockChatMessage, id: 1, usage: { input_tokens: 100 } },
			{ ...MockChatMessage, id: 2 },
			{ ...MockChatMessage, id: 3, usage: { input_tokens: 300 } },
		];
		const result = getLatestContextUsage(messages);
		expect(result?.inputTokens).toBe(300);
	});

	it("returns null when a compaction summary is newer than usage", () => {
		const messages = [
			{ ...MockChatMessage, id: 1, usage: { input_tokens: 100 } },
			compactionSummaryMessage,
		];
		expect(getLatestContextUsage(messages)).toBeNull();
	});

	it("returns null when a context clear is newer than usage", () => {
		const messages = [
			{ ...MockChatMessage, id: 1, usage: { input_tokens: 100 } },
			{
				...MockChatMessage,
				id: 2,
				role: "tool" as const,
				content: [{ type: "tool-result" as const, tool_name: "chat_cleared" }],
			},
		];
		expect(getLatestContextUsage(messages)).toBeNull();
	});

	it("returns null when no messages have usage data", () => {
		const messages = [MockChatMessage, { ...MockChatMessage, id: 2 }];
		expect(getLatestContextUsage(messages)).toBeNull();
	});

	it("returns usage when it is newer than a compaction summary", () => {
		const messages = [
			compactionSummaryMessage,
			{ ...MockChatMessage, id: 3, usage: { input_tokens: 300 } },
		];
		const result = getLatestContextUsage(messages);
		expect(result?.inputTokens).toBe(300);
	});
});

// ---------------------------------------------------------------------------
// getParentChatID
// ---------------------------------------------------------------------------

describe("getParentChatID", () => {
	it("returns undefined for undefined chat", () => {
		expect(getParentChatID(undefined)).toBeUndefined();
	});

	it("returns undefined when parent_chat_id is not present", () => {
		const chat = { id: "c1", title: "test" } as TypesGen.Chat;
		expect(getParentChatID(chat)).toBeUndefined();
	});

	it("returns the parent_chat_id when it is a non-empty string", () => {
		const chat = {
			id: "c1",
			title: "test",
			parent_chat_id: "parent-1",
		} as TypesGen.Chat;
		expect(getParentChatID(chat)).toBe("parent-1");
	});

	it("returns undefined when parent_chat_id is an empty string", () => {
		const chat = {
			id: "c1",
			title: "test",
			parent_chat_id: "",
		} as TypesGen.Chat;
		expect(getParentChatID(chat)).toBeUndefined();
	});

	it("returns undefined when parent_chat_id is only whitespace", () => {
		const chat = {
			id: "c1",
			title: "test",
			parent_chat_id: "   ",
		} as TypesGen.Chat;
		expect(getParentChatID(chat)).toBeUndefined();
	});
});

// ---------------------------------------------------------------------------
// resolveModelFromChatConfig
// ---------------------------------------------------------------------------

describe("resolveModelFromChatConfig", () => {
	const options: ModelSelectorOption[] = [
		buildOption("openai:gpt-4", "openai", "gpt-4"),
		buildOption("anthropic:claude-3", "anthropic", "claude-3"),
	];

	it("returns empty string when no model options exist", () => {
		expect(resolveModelFromChatConfig({ model: "gpt-4" }, [])).toBe("");
	});

	it("returns first option when modelConfig is undefined", () => {
		expect(resolveModelFromChatConfig(undefined, options)).toBe("openai:gpt-4");
	});

	it("matches by exact model id", () => {
		const config = { model: "anthropic:claude-3" };
		expect(resolveModelFromChatConfig(config, options)).toBe(
			"anthropic:claude-3",
		);
	});

	it("returns first option when no match is found", () => {
		const config = { model: "unknown-model" };
		expect(resolveModelFromChatConfig(config, options)).toBe("openai:gpt-4");
	});

	it("returns first option when modelConfig is an empty object", () => {
		expect(resolveModelFromChatConfig({}, options)).toBe("openai:gpt-4");
	});
});

// ---------------------------------------------------------------------------
// getWorkspaceAgent
// ---------------------------------------------------------------------------

describe("getWorkspaceAgent", () => {
	const buildAgent = (id: string): TypesGen.WorkspaceAgent => ({
		...MockWorkspaceAgent,
		id,
		name: `agent-${id}`,
	});

	const buildWorkspace = (
		...agentsByResource: TypesGen.WorkspaceResource["agents"][]
	): TypesGen.Workspace => ({
		...MockWorkspace,
		latest_build: {
			...MockWorkspace.latest_build,
			resources: agentsByResource.map((agents) => ({
				...MockWorkspaceResource,
				agents,
			})),
		},
	});

	it("returns undefined when workspace is undefined", () => {
		expect(getWorkspaceAgent(undefined, "agent-1")).toBeUndefined();
	});

	it("returns undefined when there are no agents", () => {
		const ws = buildWorkspace([]);
		expect(getWorkspaceAgent(ws, "agent-1")).toBeUndefined();
	});

	it("returns the matching agent by id", () => {
		const ws = buildWorkspace([buildAgent("a1"), buildAgent("a2")]);
		expect(getWorkspaceAgent(ws, "a2")).toEqual(
			expect.objectContaining({ id: "a2" }),
		);
	});

	it("returns undefined when workspaceAgentId does not match", () => {
		const ws = buildWorkspace([buildAgent("a1"), buildAgent("a2")]);
		expect(getWorkspaceAgent(ws, "no-match")).toBeUndefined();
	});

	it("returns undefined when workspaceAgentId is undefined", () => {
		const ws = buildWorkspace([buildAgent("a1")]);
		expect(getWorkspaceAgent(ws, undefined)).toBeUndefined();
	});

	it("collects agents from multiple resources", () => {
		const ws = buildWorkspace([buildAgent("r1-a1")], [buildAgent("r2-a1")]);
		expect(getWorkspaceAgent(ws, "r2-a1")).toEqual(
			expect.objectContaining({ id: "r2-a1" }),
		);
	});

	it("handles resources with no agents array", () => {
		const ws = buildWorkspace(undefined, [buildAgent("a1")]);
		expect(getWorkspaceAgent(ws, "a1")).toEqual(
			expect.objectContaining({ id: "a1" }),
		);
	});
});
