import { describe, expect, it } from "vitest";
import { prepareBlockRows } from "./blockRows";
import type { MergedTool, RenderBlock } from "./types";

const tool = (id: string, name = "execute"): MergedTool => ({
	id,
	name,
	isError: false,
	status: "completed",
});

describe("prepareBlockRows", () => {
	it("renders reads as groups, skips blocks without a row, and appends block-less tools", () => {
		const reads = [tool("read-1", "read_file"), tool("read-2", "read_file")];
		const single = tool("read-3", "read_file");
		const execute = tool("execute-1");
		const blockless = tool("blockless");

		const rows = prepareBlockRows(
			[
				{ type: "tool", id: "read-1" },
				{ type: "tool", id: "read-2" },
				{ type: "sources", sources: [] },
				{ type: "tool", id: "read-3" },
				{ type: "tool", id: "execute-1" },
				{ type: "tool", id: "unresolved" },
			],
			[...reads, single, execute, blockless],
			{ isStreaming: false },
		);

		expect(rows).toEqual([
			{ type: "reads", key: "read-1", tools: reads },
			{ type: "reads", key: "read-3", tools: [single] },
			{ type: "tool", key: "execute-1", tool: execute },
			{ type: "tool", key: "blockless", tool: blockless },
		]);
	});

	it.each<[string, RenderBlock[], boolean[]]>([
		["it is the last block", [{ type: "thinking", text: "a" }], [true]],
		[
			"a block without a row follows it",
			[
				{ type: "thinking", text: "a" },
				{ type: "sources", sources: [] },
			],
			[false],
		],
		[
			"later reasoning follows it",
			[
				{ type: "thinking", text: "a" },
				{ type: "tool", id: "execute-1" },
				{ type: "thinking", text: "b" },
			],
			[false, true],
		],
	])("streams reasoning only when %s", (_, blocks, streaming) => {
		const rows = prepareBlockRows(blocks, [tool("execute-1")], {
			isStreaming: true,
		});

		expect(
			rows.flatMap((row) => (row.type === "thinking" ? [row.isStreaming] : [])),
		).toEqual(streaming);
	});

	it("keeps unique row keys when the live turn persists as a message", () => {
		const blocks: RenderBlock[] = [
			{ type: "thinking", text: "plan" },
			{ type: "response", text: "searching", beforeProviderTool: true },
			{ type: "response", text: "found it" },
			{ type: "tool", id: "execute-1" },
			{ type: "thinking", text: "check" },
			{ type: "tool", id: "execute-2" },
			{ type: "thinking", text: "done" },
		];
		const keys = (tools: MergedTool[], isStreaming: boolean) =>
			prepareBlockRows(blocks, tools, { isStreaming }).map((row) => row.key);

		const live = keys([tool("execute-1")], true);
		const persisted = keys([tool("execute-1"), tool("execute-2")], false);

		expect(persisted).toEqual(live);
		expect(new Set(persisted).size).toBe(blocks.length);
	});
});
