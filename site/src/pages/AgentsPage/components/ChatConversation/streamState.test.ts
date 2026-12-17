import { describe, expect, it } from "vitest";
import type { ChatMessage, ChatMessagePart } from "#/api/typesGenerated";
import {
	MockACPTranscriptDeltas,
	MockACPWaitingResult,
	MockACPWaitResult,
} from "#/testHelpers/acp";
import { MockChatMessage } from "#/testHelpers/chatEntities";
import { ACPToolNames } from "../ChatElements/tools/acpToolNames";
import {
	getPendingToolCallIDs,
	parseMessagesWithMergedTools,
} from "./messageParsing";
import {
	applyMessagePartToStreamState,
	buildStreamTools,
	createEmptyStreamState,
	excludeDurableCallResults,
} from "./streamState";
import type { StreamState } from "./types";

describe("createEmptyStreamState", () => {
	it("returns fresh state with empty blocks and tool maps", () => {
		const state = createEmptyStreamState();
		expect(state.blocks).toEqual([]);
		expect(state.toolCalls).toEqual({});
		expect(state.toolResults).toEqual({});
	});
});

describe("applyMessagePartToStreamState", () => {
	it("creates new state with response block from text part on null prev", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "text",
			text: "Hello",
		});
		expect(result).not.toBeNull();
		expect(result!.blocks).toEqual([{ type: "response", text: "Hello" }]);
	});

	it("appends text to existing response block", () => {
		const prev: StreamState = {
			blocks: [{ type: "response", text: "Hello" }],
			toolCalls: {},
			toolResults: {},
			sources: [],
		};
		const result = applyMessagePartToStreamState(prev, {
			type: "text",
			text: " world",
		});
		expect(result!.blocks).toHaveLength(1);
		expect(result!.blocks[0]).toEqual({
			type: "response",
			text: "Hello world",
		});
	});

	it("returns prev when text part has empty text", () => {
		const prev = createEmptyStreamState();
		const result = applyMessagePartToStreamState(prev, {
			type: "text",
			text: "",
		});
		expect(result).toBe(prev);
	});

	it("creates thinking block from reasoning part", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "reasoning",
			text: "Let me reason...",
		});
		expect(result).not.toBeNull();
		expect(result!.blocks).toEqual([
			{ type: "thinking", text: "Let me reason..." },
		]);
	});

	it("returns prev for reasoning part with empty text", () => {
		const prev = createEmptyStreamState();
		const result = applyMessagePartToStreamState(prev, {
			type: "reasoning",
			text: "",
		});
		expect(result).toBe(prev);
	});

	it("returns prev for text part with whitespace-only text", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "text",
			text: "   ",
		});
		expect(result).toBeNull();
	});

	it("returns prev for reasoning part with whitespace-only text", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "reasoning",
			text: "  \n\t  ",
		});
		expect(result).toBeNull();
	});

	it.each([
		{ partType: "text", blockType: "response" },
		{ partType: "reasoning", blockType: "thinking" },
	] as const)(
		"keeps whitespace-only $partType deltas between paragraphs",
		({ partType, blockType }) => {
			let state: StreamState | null = null;
			for (const text of ["writing.", "\n\n", "Like this"]) {
				state = applyMessagePartToStreamState(state, { type: partType, text });
			}
			expect(state?.blocks).toEqual([
				{ type: blockType, text: "writing.\n\nLike this" },
			]);
		},
	);

	it("returns prev for workspace file reference parts", () => {
		const prev = createEmptyStreamState();
		const result = applyMessagePartToStreamState(prev, {
			type: "workspace-file-reference",
			workspace_file_path: "/home/coder/.coder/chats/chat-1/files/data.csv",
			workspace_file_name: "data.csv",
			workspace_file_size: 42,
			workspace_file_workspace_id: "ws-1",
		});

		expect(result).toBe(prev);
	});

	it("creates tool call entry from tool-call part", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "tool-call",
			tool_name: "bash",
			tool_call_id: "tc-1",
			args: { command: "ls" },
		});
		expect(result).not.toBeNull();
		expect(result!.toolCalls["tc-1"]).toEqual({
			id: "tc-1",
			name: "bash",
			args: { command: "ls" },
			argsRaw: undefined,
		});
		expect(result!.blocks).toEqual([{ type: "tool", id: "tc-1" }]);
	});

	it("propagates parsed_commands from a tool-call part", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "tool-call",
			tool_name: "execute",
			tool_call_id: "tc-1",
			args: { command: "cd /repo && git pull" },
			parsed_commands: [
				["cd", "/repo"],
				["git", "pull"],
			],
		});
		expect(result).not.toBeNull();
		expect(result!.toolCalls["tc-1"].parsedCommands).toEqual([
			["cd", "/repo"],
			["git", "pull"],
		]);
	});

	it("keeps startedAt when a later delta omits created_at", () => {
		const finalized = applyMessagePartToStreamState(null, {
			type: "tool-call",
			tool_name: "execute",
			tool_call_id: "tc-1",
			args: { command: "make build" },
			created_at: "2025-01-01T00:00:00.000Z",
		});
		const afterDelta = applyMessagePartToStreamState(finalized, {
			type: "tool-call",
			tool_call_id: "tc-1",
			args_delta: "",
		});
		expect(afterDelta!.toolCalls["tc-1"].startedAt).toBe(
			"2025-01-01T00:00:00.000Z",
		);
	});

	it("generates fallback tool call ID when missing", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "tool-call",
			tool_name: "run",
		});
		expect(result).not.toBeNull();
		const ids = Object.keys(result!.toolCalls);
		expect(ids).toHaveLength(1);
		expect(ids[0]).toMatch(/^tool-call-1-\d+$/);
	});

	it("does not collide IDs for multiple tool calls with the same name", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "bash",
			args: { command: "ls" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "bash",
			args: { command: "pwd" },
		});
		const ids = Object.keys(state!.toolCalls);
		expect(ids).toHaveLength(2);
		// The two calls must have distinct IDs.
		expect(ids[0]).not.toBe(ids[1]);
		// Each call must retain its own args.
		const calls = Object.values(state!.toolCalls);
		const args = calls.map((c) => c.args);
		expect(args).toContainEqual({ command: "ls" });
		expect(args).toContainEqual({ command: "pwd" });
	});

	it("does not collide IDs for multiple tool results with the same name", () => {
		let state: StreamState | null = null;
		// Two tool calls with the same name, each receiving a separate result.
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "bash",
			args: { command: "ls" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "bash",
			args: { command: "pwd" },
		});
		const callIds = Object.keys(state!.toolCalls);
		expect(callIds).toHaveLength(2);

		// First result arrives without a tool_call_id.
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "bash",
			result: { output: "file.txt" },
		});
		// Second result arrives without a tool_call_id.
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "bash",
			result: { output: "/home" },
		});

		const resultIds = Object.keys(state!.toolResults);
		expect(resultIds).toHaveLength(2);
		// The two results must have distinct IDs.
		expect(resultIds[0]).not.toBe(resultIds[1]);
		// Each result must retain its own output.
		const results = Object.values(state!.toolResults);
		const outputs = results.map((r) => r.result);
		expect(outputs).toContainEqual({ output: "file.txt" });
		expect(outputs).toContainEqual({ output: "/home" });
	});

	it("creates tool result entry from tool-result part", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "tool-result",
			tool_name: "bash",
			tool_call_id: "tc-1",
			result: { output: "file.txt" },
		});
		expect(result).not.toBeNull();
		expect(result!.toolResults["tc-1"]).toMatchObject({
			id: "tc-1",
			name: "bash",
			result: { output: "file.txt" },
			isError: false,
		});
	});

	it("keeps the media flag on a streamed tool result", () => {
		const state = applyMessagePartToStreamState(null, {
			type: "tool-result",
			tool_name: "playwright__browser_take_screenshot",
			tool_call_id: "tc-1",
			result: { data: "AAAA", mime_type: "image/png", text: "done" },
			is_media: true,
		});
		expect(state?.toolResults["tc-1"].isMedia).toBe(true);
		expect(buildStreamTools({}, state?.toolResults)[0].isMedia).toBe(true);
	});

	it("accumulates tool result deltas until a final result arrives", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			args: { question: "What is the safe path?" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result_delta: "Use ",
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result_delta: "small steps.",
		});

		expect(state).not.toBeNull();
		expect(state!.toolResults["call-advisor-1"]).toMatchObject({
			id: "call-advisor-1",
			name: "advisor",
			result: "Use small steps.",
			resultRaw: "Use small steps.",
			isError: false,
			isStreaming: true,
		});
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("running");

		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result: {
				type: "advice",
				advice: "Use small steps.",
				advisor_model: "test-provider/test-model",
				remaining_uses: "2",
			},
		});

		expect(state!.toolResults["call-advisor-1"]).toMatchObject({
			id: "call-advisor-1",
			name: "advisor",
			result: {
				type: "advice",
				advice: "Use small steps.",
				advisor_model: "test-provider/test-model",
				remaining_uses: "2",
			},
			isError: false,
		});
		expect(state!.toolResults["call-advisor-1"].isStreaming).toBeUndefined();
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("completed");
	});

	it("completes a streamed tool result when an empty delta carries the final result", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "advisor",
			tool_call_id: "call-advisor-2",
			args: { question: "What is the safe path?" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-2",
			result_delta: "Use ",
		});

		expect(state!.toolResults["call-advisor-2"]).toMatchObject({
			result: "Use ",
			isStreaming: true,
		});
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("running");

		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-2",
			result_delta: "",
			result: {
				type: "advice",
				advice: "Use small steps.",
				advisor_model: "test-provider/test-model",
				remaining_uses: "2",
			},
		});

		expect(state!.toolResults["call-advisor-2"]).toMatchObject({
			result: {
				type: "advice",
				advice: "Use small steps.",
				advisor_model: "test-provider/test-model",
				remaining_uses: "2",
			},
			isError: false,
		});
		expect(state!.toolResults["call-advisor-2"].isStreaming).toBeUndefined();
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("completed");
	});

	it("marks a streamed tool result as error when an empty delta carries is_error", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "advisor",
			tool_call_id: "call-advisor-3",
			args: { question: "What is the safe path?" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-3",
			result_delta: "partial advice",
			reasoning_delta: "transient reasoning",
		});

		expect(state!.toolResults["call-advisor-3"]).toMatchObject({
			result: "partial advice",
			isStreaming: true,
		});
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("running");

		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-3",
			result_delta: "",
			is_error: true,
		});

		expect(state!.toolResults["call-advisor-3"]).toMatchObject({
			result: "partial advice",
			isError: true,
			reasoning: undefined,
		});
		expect(state!.toolResults["call-advisor-3"].isStreaming).toBeUndefined();
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("error");
	});

	it("ignores empty tool result deltas", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "edit_files",
			tool_call_id: "edit-1",
			args: { files: "[]" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "edit_files",
			tool_call_id: "edit-1",
			result_delta: "",
		});

		expect(state).not.toBeNull();
		expect(state!.toolResults["edit-1"]).toBeUndefined();
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("running");
	});

	it.each([
		{ first: "checking ", second: "tradeoffs", expected: "checking tradeoffs" },
		{
			first: ' {"thinking":',
			second: ' "keep whitespace"} ',
			expected: ' {"thinking": "keep whitespace"} ',
		},
		{ first: " ", second: "\n", expected: " \n" },
	])(
		"accumulates advisor reasoning as plain text: $expected",
		({ first, second, expected }) => {
			let state: StreamState | null = null;
			state = applyMessagePartToStreamState(state, {
				type: "tool-call",
				tool_name: "advisor",
				tool_call_id: "call-advisor-1",
				args: { question: "What is the safe path?" },
			});
			state = applyMessagePartToStreamState(state, {
				type: "tool-result",
				tool_name: "advisor",
				tool_call_id: "call-advisor-1",
				result_delta: "",
				reasoning_delta: first,
			});
			state = applyMessagePartToStreamState(state, {
				type: "tool-result",
				tool_name: "advisor",
				tool_call_id: "call-advisor-1",
				reasoning_delta: second,
				result_delta: "Use small steps.",
			});

			expect(state).not.toBeNull();
			expect(state?.toolResults["call-advisor-1"]).toMatchObject({
				id: "call-advisor-1",
				name: "advisor",
				reasoning: expected,
				result: "Use small steps.",
				resultRaw: "Use small steps.",
				isStreaming: true,
			});
			expect(
				buildStreamTools(state?.toolCalls, state?.toolResults)[0],
			).toMatchObject({
				status: "running",
				reasoning: expected,
				result: "Use small steps.",
			});
		},
	);

	it("clears streaming advisor reasoning on reset and final result", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			args: { question: "What is the safe path?" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			reasoning_delta: "stale thinking",
			result_delta: "stale advice",
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result_reset: true,
		});

		expect(state?.toolResults["call-advisor-1"]).toBeUndefined();

		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			reasoning_delta: "fresh thinking",
		});
		expect(state?.toolResults["call-advisor-1"].reasoning).toBe(
			"fresh thinking",
		);
		expect(
			buildStreamTools(state?.toolCalls, state?.toolResults)[0].status,
		).toBe("running");

		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result: {
				type: "advice",
				advice: "Use small steps.",
				remaining_uses: "2",
			},
		});

		expect(state?.toolResults["call-advisor-1"].reasoning).toBeUndefined();
		expect(
			buildStreamTools(state?.toolCalls, state?.toolResults)[0],
		).toMatchObject({
			status: "completed",
			result: {
				type: "advice",
				advice: "Use small steps.",
				remaining_uses: "2",
			},
		});
	});

	it("resets streaming tool result deltas", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			args: { question: "What is the safe path?" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result_delta: "stale advice",
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result_reset: true,
		});

		expect(state).not.toBeNull();
		expect(state!.toolResults["call-advisor-1"]).toBeUndefined();
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("running");

		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result_delta: "fresh advice",
		});
		expect(state!.toolResults["call-advisor-1"]).toMatchObject({
			result: "fresh advice",
			resultRaw: "fresh advice",
			isStreaming: true,
		});
	});

	it("replaces streamed tool result deltas with a final error", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			args: { question: "What is the safe path?" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result_delta: "partial advice",
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result: { type: "error", error: "advisor failed" },
			is_error: true,
		});

		expect(state).not.toBeNull();
		expect(state!.toolResults["call-advisor-1"]).toMatchObject({
			result: { type: "error", error: "advisor failed" },
			isError: true,
		});
		expect(state!.toolResults["call-advisor-1"].isStreaming).toBeUndefined();
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("error");
	});

	it("clears streaming state for bare error tool results", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			args: { question: "What is the safe path?" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			result_delta: "partial advice",
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "advisor",
			tool_call_id: "call-advisor-1",
			is_error: true,
		});

		expect(state!.toolResults["call-advisor-1"].isStreaming).toBeUndefined();
		expect(
			buildStreamTools(state!.toolCalls, state!.toolResults)[0].status,
		).toBe("error");
	});

	it("accumulates multiple tool calls in sequence", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "bash",
			tool_call_id: "tc-1",
			args: { cmd: "ls" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "read",
			tool_call_id: "tc-2",
			args: { path: "/tmp" },
		});
		expect(Object.keys(state!.toolCalls)).toHaveLength(2);
		expect(state!.blocks).toHaveLength(2);
	});

	it("accumulates args via args_delta across multiple tool-call parts", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_call_id: "tc-1",
			tool_name: "bash",
			args_delta: '{"com',
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_call_id: "tc-1",
			tool_name: "bash",
			args_delta: 'mand":"ls"}',
		});
		expect(state).not.toBeNull();
		expect(state!.toolCalls["tc-1"].args).toEqual({ command: "ls" });
		expect(state!.toolCalls["tc-1"].argsRaw).toBe('{"command":"ls"}');
	});

	it("accepts complete args without args_delta", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_call_id: "tc-1",
			tool_name: "bash",
			args: { command: "ls" },
		});
		expect(state).not.toBeNull();
		expect(state!.toolCalls["tc-1"].args).toEqual({ command: "ls" });
	});

	it("skips provider_executed tool-call parts", () => {
		const prev = createEmptyStreamState();
		const result = applyMessagePartToStreamState(prev, {
			type: "tool-call",
			tool_name: "code_execution",
			tool_call_id: "tc-1",
			provider_executed: true,
		});
		expect(result).toBe(prev);
		expect(prev.toolCalls).toEqual({});
	});

	it("records a provider_executed tool-result part without a tool card", () => {
		const part: ChatMessagePart = {
			type: "tool-result",
			tool_name: "code_execution",
			tool_call_id: "tc-1",
			provider_executed: true,
			result: { output: "search results" },
		};
		const state = applyMessagePartToStreamState(null, part);
		expect(state).toEqual({
			...createEmptyStreamState(),
			providerToolRan: true,
		});
		expect(applyMessagePartToStreamState(state, part)).toBe(state);
	});

	it("streams tagged sources under their web_search call, untagged ones in the source row", () => {
		let state = applyMessagePartToStreamState(null, {
			type: "tool-call",
			tool_name: "web_search",
			tool_call_id: "ws-1",
			args: { type: "search", queries: JSON.stringify(["coder"]) },
			provider_executed: true,
		});
		state = applyMessagePartToStreamState(state, {
			type: "source",
			tool_call_id: "ws-1",
			url: "https://coder.com/changelog",
		});
		const afterFirstPage = state;
		state = applyMessagePartToStreamState(state, {
			type: "source",
			tool_call_id: "ws-1",
			url: "https://coder.com/changelog",
		});
		expect(state).toBe(afterFirstPage);

		expect(buildStreamTools(state?.toolCalls, state?.toolResults)).toEqual([
			expect.objectContaining({
				id: "ws-1",
				status: "running",
				providerExecuted: true,
				foundPages: [{ url: "https://coder.com/changelog", title: "" }],
			}),
		]);

		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "web_search",
			tool_call_id: "ws-1",
			provider_executed: true,
			result: {},
		});
		state = applyMessagePartToStreamState(state, {
			type: "source",
			url: "https://coder.com/changelog",
			title: "Coder changelog",
		});
		expect(buildStreamTools(state?.toolCalls, state?.toolResults)).toEqual([
			expect.objectContaining({
				id: "ws-1",
				result: {},
				status: "completed",
				foundPages: [{ url: "https://coder.com/changelog", title: "" }],
			}),
		]);
		expect(state?.blocks).toEqual([
			{ type: "tool", id: "ws-1" },
			{
				type: "sources",
				sources: [
					{ url: "https://coder.com/changelog", title: "Coder changelog" },
				],
			},
		]);
		expect(state?.sources).toEqual([
			{ url: "https://coder.com/changelog", title: "Coder changelog" },
		]);
	});

	it("keeps found pages when later tool-call deltas arrive", () => {
		let state = applyMessagePartToStreamState(null, {
			type: "tool-call",
			tool_name: "web_search",
			tool_call_id: "ws-1",
			provider_executed: true,
		});
		state = applyMessagePartToStreamState(state, {
			type: "source",
			tool_call_id: "ws-1",
			url: "https://coder.com",
			title: "Coder",
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "web_search",
			tool_call_id: "ws-1",
			args: { query: "coder" },
		});
		expect(state?.toolCalls["ws-1"]).toMatchObject({
			args: { query: "coder" },
			providerExecuted: true,
			foundPages: [{ url: "https://coder.com", title: "Coder" }],
		});
	});

	it("adds a file block from a file part with data", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "file",
			media_type: "image/png",
			data: "iVBORw0KGgo=",
		});
		expect(result).not.toBeNull();
		expect(result!.blocks).toHaveLength(1);
		expect(result!.blocks[0]).toMatchObject({
			type: "file",
			media_type: "image/png",
			data: "iVBORw0KGgo=",
		});
	});

	it("adds a file block from a file part with file_id", () => {
		const result = applyMessagePartToStreamState(null, {
			type: "file",
			media_type: "image/png",
			file_id: "abc-123",
		});
		expect(result).not.toBeNull();
		expect(result!.blocks).toHaveLength(1);
		expect(result!.blocks[0]).toMatchObject({
			type: "file",
			media_type: "image/png",
			file_id: "abc-123",
		});
	});

	it("returns prev for file part without data or file_id", () => {
		const prev = createEmptyStreamState();
		const result = applyMessagePartToStreamState(prev, {
			type: "file",
			media_type: "image/png",
		});
		expect(result).toBe(prev);
	});

	it("returns prev for file-reference part (not a streaming type)", () => {
		const prev = createEmptyStreamState();
		const result = applyMessagePartToStreamState(prev, {
			type: "file-reference",
			file_name: "main.go",
			start_line: 1,
			end_line: 10,
			content: "package main",
		});
		expect(result).toBe(prev);
	});

	it("adds a sources block from a source part", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "source",
			url: "https://example.com",
			title: "Example",
		});
		expect(state).not.toBeNull();
		expect(state!.sources).toEqual([
			{ url: "https://example.com", title: "Example" },
		]);
		expect(state!.blocks).toHaveLength(1);
		expect(state!.blocks[0]).toEqual({
			type: "sources",
			sources: [{ url: "https://example.com", title: "Example" }],
		});

		// A second source with a different URL groups into the same block.
		state = applyMessagePartToStreamState(state, {
			type: "source",
			url: "https://other.com",
			title: "Other",
		});
		expect(state!.sources).toHaveLength(2);
		expect(state!.blocks).toHaveLength(1);
		expect(state!.blocks[0]).toEqual({
			type: "sources",
			sources: [
				{ url: "https://example.com", title: "Example" },
				{ url: "https://other.com", title: "Other" },
			],
		});
	});

	it("keeps streamed text together and its citations after it", () => {
		let state: StreamState | null = null;
		const parts: ChatMessagePart[] = [
			{ type: "text", text: "Go 1.27 " },
			{ type: "source", url: "https://go.dev/doc/go1.27", title: "Go 1.27" },
			{ type: "text", text: "is out." },
			// A paragraph break streamed as its own delta stays in the text.
			{ type: "text", text: "\n\n" },
			{ type: "text", text: "Go 1.28 is next." },
		];
		for (const part of parts) {
			state = applyMessagePartToStreamState(state, part);
		}
		expect(state!.blocks).toEqual([
			{ type: "response", text: "Go 1.27 is out.\n\nGo 1.28 is next." },
			{
				type: "sources",
				sources: [{ url: "https://go.dev/doc/go1.27", title: "Go 1.27" }],
			},
		]);
	});

	it("deduplicates sources with the same URL", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "source",
			url: "https://example.com",
			title: "Example",
		});
		const afterFirst = state;
		state = applyMessagePartToStreamState(state, {
			type: "source",
			url: "https://example.com",
			title: "Example",
		});
		// Second application returns prev unchanged.
		expect(state).toBe(afterFirst);
		expect(state!.sources).toHaveLength(1);
	});

	it("produces correct tool-result shape with is_error through buildStreamTools", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "bash",
			tool_call_id: "tc-1",
			args: { command: "rm -rf /" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "bash",
			tool_call_id: "tc-1",
			result: { error: "permission denied" },
			is_error: true,
		});
		expect(state).not.toBeNull();
		expect(state!.toolResults["tc-1"]).toMatchObject({
			id: "tc-1",
			name: "bash",
			result: { error: "permission denied" },
			isError: true,
		});
		const tools = buildStreamTools(state!.toolCalls, state!.toolResults);
		expect(tools).toHaveLength(1);
		expect(tools[0]).toEqual({
			id: "tc-1",
			name: "bash",
			args: { command: "rm -rf /" },
			result: { error: "permission denied" },
			isError: true,
			status: "error",
		});
	});
});

describe("startedAt", () => {
	it("keeps the first reasoning or tool part timestamp", () => {
		const thinking = applyMessagePartToStreamState(null, {
			type: "reasoning",
			text: "Plan",
			created_at: "2026-03-10T00:00:02.000Z",
		});
		const delta = applyMessagePartToStreamState(thinking, {
			type: "reasoning",
			text: " more",
			created_at: "2026-03-10T00:00:02.000Z",
		});

		expect(delta?.startedAt).toBe("2026-03-10T00:00:02.000Z");

		const called = applyMessagePartToStreamState(delta, {
			type: "tool-call",
			tool_call_id: "x",
			tool_name: "execute",
			args: { command: "pwd" },
			created_at: "2026-03-10T00:00:05.000Z",
		});
		expect(called?.startedAt).toBe("2026-03-10T00:00:02.000Z");
	});

	it("ignores text parts", () => {
		const state = applyMessagePartToStreamState(null, {
			type: "text",
			text: "Hi",
		});

		expect(state?.startedAt).toBeUndefined();
	});
});

describe("buildStreamTools", () => {
	it("returns empty array for null toolCalls", () => {
		expect(buildStreamTools(null, null)).toEqual([]);
	});

	it("returns running status for calls without results", () => {
		const state: StreamState = {
			blocks: [{ type: "tool", id: "tc-1" }],
			toolCalls: {
				"tc-1": { id: "tc-1", name: "bash", args: { cmd: "ls" } },
			},
			toolResults: {},
			sources: [],
		};
		const tools = buildStreamTools(state.toolCalls, state.toolResults);
		expect(tools).toHaveLength(1);
		expect(tools[0].status).toBe("running");
	});

	it("returns completed status when call has a result", () => {
		const state: StreamState = {
			blocks: [],
			toolCalls: {
				"tc-1": { id: "tc-1", name: "bash" },
			},
			toolResults: {
				"tc-1": {
					id: "tc-1",
					name: "bash",
					result: "ok",
					isError: false,
				},
			},
			sources: [],
		};
		const tools = buildStreamTools(state.toolCalls, state.toolResults);
		expect(tools[0].status).toBe("completed");
	});

	it("includes orphan results with no matching call", () => {
		const state: StreamState = {
			blocks: [],
			toolCalls: {},
			toolResults: {
				"tc-1": {
					id: "tc-1",
					name: "bash",
					result: "output",
					isError: false,
				},
			},
			sources: [],
		};
		const tools = buildStreamTools(state.toolCalls, state.toolResults);
		expect(tools).toHaveLength(1);
		expect(tools[0].status).toBe("completed");
	});

	it("renders Coder MCP workspace tools as their built-in equivalents", () => {
		const tools = buildStreamTools(
			{
				"tc-1": { id: "tc-1", name: "coder__coder_workspace_process_output" },
			},
			{
				"tc-1": {
					id: "tc-1",
					name: "coder__coder_workspace_process_output",
					isError: false,
					mcpServerConfigId: "mcp-1",
				},
			},
		);
		expect(tools[0].name).toBe("process_output");
	});
});

describe("excludeDurableCallResults", () => {
	const applyParts = (parts: readonly ChatMessagePart[]): StreamState => {
		const state = parts.reduce<StreamState | null>(
			applyMessagePartToStreamState,
			null,
		);
		if (!state) {
			throw new Error("Test parts must produce stream state.");
		}
		return state;
	};

	const mockDurableAdvisorMessage: ChatMessage = {
		...MockChatMessage,
		id: 25,
		role: "assistant",
		content: [
			{
				type: "tool-call",
				tool_call_id: "call-advisor",
				tool_name: "advisor",
				args: {
					question: "on or off by default?",
					model_intent: "Checking the default",
				},
			},
		],
	};
	const mockMessagesByID = new Map([
		[mockDurableAdvisorMessage.id, mockDurableAdvisorMessage],
	]);

	// The server persists the assistant message before the tool runs, so
	// these parts arrive with no live tool-call for the same ID.
	const mockAdvisorResultParts: ChatMessagePart[] = [
		{
			type: "tool-result",
			tool_call_id: "call-advisor",
			tool_name: "advisor",
			reasoning_delta: "Weighing the default",
		},
		{
			type: "tool-result",
			tool_call_id: "call-advisor",
			tool_name: "advisor",
			result_delta: "Turn it on",
		},
	];

	it("removes a streamed result whose call is durable and leaves no live output", () => {
		const state = applyParts(mockAdvisorResultParts);

		expect(excludeDurableCallResults(state, mockMessagesByID)).toBeNull();
	});

	it("keeps live tool calls, unrelated results, and text", () => {
		const state = applyParts([
			{
				type: "tool-call",
				tool_call_id: "call-live",
				tool_name: "execute",
				args: { command: "ls" },
			},
			...mockAdvisorResultParts,
			{
				type: "tool-result",
				tool_call_id: "call-orphan",
				tool_name: "execute",
				result: "ok",
			},
			{ type: "text", text: "Done" },
		]);

		const live = excludeDurableCallResults(state, mockMessagesByID);

		expect(live?.blocks).toEqual([
			{ type: "tool", id: "call-live" },
			{ type: "tool", id: "call-orphan" },
			{ type: "response", text: "Done" },
		]);
		expect(Object.keys(live?.toolCalls ?? {})).toEqual(["call-live"]);
		expect(Object.keys(live?.toolResults ?? {})).toEqual(["call-orphan"]);
	});

	it("drops a live call that shares a durable call's ID", () => {
		const state = applyParts([
			{
				type: "tool-call",
				tool_call_id: "call-advisor",
				tool_name: "advisor",
				args: { question: "on or off by default?" },
			},
			...mockAdvisorResultParts,
		]);

		expect(excludeDurableCallResults(state, mockMessagesByID)).toBeNull();
	});

	it("returns the same stream when nothing belongs to a durable call", () => {
		const state = applyParts([{ type: "text", text: "Hello" }]);

		expect(excludeDurableCallResults(state, mockMessagesByID)).toBe(state);
	});

	it("overlays streamed advisor output on the durable call and leaves no live tool", () => {
		const messages: ChatMessage[] = [
			{
				...MockChatMessage,
				id: 24,
				role: "user",
				content: [{ type: "text", text: "Should this be on by default?" }],
			},
			mockDurableAdvisorMessage,
		];
		const parseWith = (streamState: StreamState) =>
			parseMessagesWithMergedTools(messages, {
				pendingToolCallIDs: getPendingToolCallIDs(messages, "running"),
				liveToolResults: streamState.toolResults,
			});
		const streamState = applyParts(mockAdvisorResultParts);

		expect(parseWith(streamState)[1]?.parsed.tools).toEqual([
			expect.objectContaining({
				id: "call-advisor",
				status: "running",
				modelIntent: "Checking the default",
				reasoning: "Weighing the default",
				result: "Turn it on",
			}),
		]);
		expect(excludeDurableCallResults(streamState, mockMessagesByID)).toBeNull();

		// A retry resets the transient output but keeps the call running.
		const resetState = applyParts([
			...mockAdvisorResultParts,
			{
				type: "tool-result",
				tool_call_id: "call-advisor",
				tool_name: "advisor",
				result_reset: true,
			},
		]);
		expect(parseWith(resetState)[1]?.parsed.tools[0]).toMatchObject({
			status: "running",
			reasoning: undefined,
			result: undefined,
		});
		expect(excludeDurableCallResults(resetState, mockMessagesByID)).toBeNull();
	});
});

describe("reference stability across text-only streaming", () => {
	it("preserves toolCalls and toolResults references during text updates", () => {
		// Set up state with a tool call and result.
		let state = applyMessagePartToStreamState(null, {
			type: "tool-call",
			tool_name: "bash",
			tool_call_id: "tc-1",
			args: { command: "ls" },
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "bash",
			tool_call_id: "tc-1",
			result: { output: "file.txt" },
		});
		const afterTools = state!;

		// Apply several text parts. The overall streamState changes, but
		// toolCalls and toolResults should keep the same object reference
		// because text parts only modify blocks.
		state = applyMessagePartToStreamState(state, {
			type: "text",
			text: "Here is ",
		});
		state = applyMessagePartToStreamState(state, {
			type: "text",
			text: "the output.",
		});

		// StreamState itself is a new object (spread in text handler).
		expect(state).not.toBe(afterTools);
		// But toolCalls and toolResults retain references.
		expect(state!.toolCalls).toBe(afterTools.toolCalls);
		expect(state!.toolResults).toBe(afterTools.toolResults);
	});

	it("changes toolCalls reference when a new tool arrives", () => {
		let state = applyMessagePartToStreamState(null, {
			type: "tool-call",
			tool_name: "bash",
			tool_call_id: "tc-1",
			args: { command: "ls" },
		});
		const afterFirst = state!;

		state = applyMessagePartToStreamState(state, {
			type: "text",
			text: "Some text.",
		});
		// Text didn't change toolCalls.
		expect(state!.toolCalls).toBe(afterFirst.toolCalls);

		// A new tool call DOES change the reference.
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "read",
			tool_call_id: "tc-2",
			args: { path: "/tmp" },
		});
		expect(state!.toolCalls).not.toBe(afterFirst.toolCalls);
	});
});

describe("compiler cache guard simulation", () => {
	// These tests replicate the compiler's $[n] !== dep guard logic
	// with real applyMessagePartToStreamState output. They prove the
	// runtime cache hit/miss behavior, not just the structural property.

	it("whole-object guard misses on every text chunk; sub-field guard never misses", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "bash",
			tool_call_id: "tc-1",
			args: { command: "ls" },
		});

		// Simulate first render: populate both cache strategies.
		let prevState = state;
		let prevToolCalls = state?.toolCalls ?? null;
		let prevToolResults = state?.toolResults ?? null;

		let wholeObjectMisses = 0;
		let subFieldMisses = 0;

		// 100 text-only chunks, simulating streaming.
		for (let i = 0; i < 100; i++) {
			state = applyMessagePartToStreamState(state, {
				type: "text",
				text: `word${i} `,
			});

			// Before: compiler guard on whole streamState.
			if (prevState !== state) {
				wholeObjectMisses++;
				prevState = state;
			}

			// After: compiler guard on toolCalls and toolResults.
			const tc = state?.toolCalls ?? null;
			const tr = state?.toolResults ?? null;
			if (prevToolCalls !== tc || prevToolResults !== tr) {
				subFieldMisses++;
				prevToolCalls = tc;
				prevToolResults = tr;
			}
		}

		// Before: buildStreamTools called 100 times (every chunk).
		expect(wholeObjectMisses).toBe(100);
		// After: buildStreamTools called 0 times (guard passes).
		expect(subFieldMisses).toBe(0);
	});

	it("sub-field guard misses only when tool data actually changes", () => {
		let state: StreamState | null = null;
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_name: "bash",
			tool_call_id: "tc-1",
			args: { command: "ls" },
		});

		let prevToolCalls = state?.toolCalls ?? null;
		let prevToolResults = state?.toolResults ?? null;
		let subFieldMisses = 0;

		const checkGuard = () => {
			const tc = state?.toolCalls ?? null;
			const tr = state?.toolResults ?? null;
			if (prevToolCalls !== tc || prevToolResults !== tr) {
				subFieldMisses++;
				prevToolCalls = tc;
				prevToolResults = tr;
			}
		};

		// 10 text chunks: 0 misses.
		for (let i = 0; i < 10; i++) {
			state = applyMessagePartToStreamState(state, {
				type: "text",
				text: `chunk${i} `,
			});
			checkGuard();
		}
		expect(subFieldMisses).toBe(0);

		// Tool result arrives: 1 miss.
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_name: "bash",
			tool_call_id: "tc-1",
			result: { output: "file.txt" },
		});
		checkGuard();
		expect(subFieldMisses).toBe(1);

		// 10 more text chunks: still 1 total miss.
		for (let i = 0; i < 10; i++) {
			state = applyMessagePartToStreamState(state, {
				type: "text",
				text: `more${i} `,
			});
			checkGuard();
		}
		expect(subFieldMisses).toBe(1);
	});
});

it("replaces an ACP wait's live preview with its user-visible transcript", () => {
	let state = applyMessagePartToStreamState(null, {
		type: "tool-call",
		tool_call_id: "wait",
		tool_name: ACPToolNames.WaitAgent,
		args: { session_id: "session" },
	});
	for (const [delta, preview] of [
		[MockACPTranscriptDeltas.slice(0, 3).join(""), MockACPWaitingResult],
		[MockACPTranscriptDeltas.slice(3).join(""), MockACPWaitResult],
	] as const) {
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_call_id: "wait",
			tool_name: ACPToolNames.WaitAgent,
			result_delta: delta,
		});
		expect(buildStreamTools(state?.toolCalls, state?.toolResults)).toEqual([
			expect.objectContaining({
				name: ACPToolNames.WaitAgent,
				status: "running",
				result: { messages: preview.messages },
			}),
		]);
	}
	expect(state?.toolResults.wait?.resultRaw).toBe("");
	state = applyMessagePartToStreamState(state, {
		type: "tool-result",
		tool_call_id: "wait",
		result_delta: '{"message_index":',
	});
	const result = MockACPWaitResult;
	state = applyMessagePartToStreamState(state, {
		type: "tool-result",
		tool_call_id: "wait",
		tool_name: ACPToolNames.WaitAgent,
		result: JSON.stringify(result),
	});
	expect(buildStreamTools(state?.toolCalls, state?.toolResults)).toEqual([
		expect.objectContaining({ status: "completed", result }),
	]);
	expect(state?.toolResults.wait?.resultRaw).toBe(JSON.stringify(result));
});

it("keeps interleaved ACP waits with matching inner tool IDs independent", () => {
	let state: StreamState | null = null;
	for (const id of ["wait-a", "wait-b"]) {
		state = applyMessagePartToStreamState(state, {
			type: "tool-call",
			tool_call_id: id,
			tool_name: ACPToolNames.WaitAgent,
		});
		state = applyMessagePartToStreamState(state, {
			type: "tool-result",
			tool_call_id: id,
			result_delta: MockACPTranscriptDeltas.slice(0, 3).join(""),
		});
	}
	state = applyMessagePartToStreamState(state, {
		type: "tool-result",
		tool_call_id: "wait-a",
		result_delta: MockACPTranscriptDeltas.slice(3).join(""),
	});
	expect(state?.toolResults["wait-a"].result).toEqual({
		messages: MockACPWaitResult.messages,
	});
	expect(state?.toolResults["wait-b"].result).toEqual({
		messages: MockACPWaitingResult.messages,
	});
	expect(
		buildStreamTools(state?.toolCalls, state?.toolResults).map(
			(tool) => tool.status,
		),
	).toEqual(["running", "running"]);
});
