import { describe, expect, it } from "vitest";
import { prepareBlockRows } from "./blockRows";
import type { MergedTool, RenderBlock } from "./types";

const mockExecuteTool: MergedTool = {
	id: "execute-1",
	name: "execute",
	isError: false,
	status: "completed",
};
const mockSecondExecuteTool: MergedTool = {
	...mockExecuteTool,
	id: "execute-2",
};
const mockBlocklessTool: MergedTool = { ...mockExecuteTool, id: "blockless" };
const mockReadFileTool: MergedTool = {
	...mockExecuteTool,
	id: "read-1",
	name: "read_file",
};
const mockSecondReadFileTool: MergedTool = {
	...mockReadFileTool,
	id: "read-2",
};
const mockThirdReadFileTool: MergedTool = { ...mockReadFileTool, id: "read-3" };

describe("prepareBlockRows", () => {
	it("renders reads as groups, skips blocks without a row, and appends block-less tools", () => {
		const rows = prepareBlockRows(
			[
				{ type: "tool", id: "read-1" },
				{ type: "tool", id: "read-2" },
				{ type: "sources", sources: [] },
				{ type: "tool", id: "read-3" },
				{ type: "tool", id: "execute-1" },
				{ type: "tool", id: "unresolved" },
			],
			[
				mockReadFileTool,
				mockSecondReadFileTool,
				mockThirdReadFileTool,
				mockExecuteTool,
				mockBlocklessTool,
			],
			{ isStreaming: false },
		);

		expect(rows).toEqual([
			{
				type: "reads",
				key: "read-1",
				tools: [mockReadFileTool, mockSecondReadFileTool],
			},
			{ type: "reads", key: "read-3", tools: [mockThirdReadFileTool] },
			{ type: "tool", key: "execute-1", tool: mockExecuteTool },
			{ type: "tool", key: "blockless", tool: mockBlocklessTool },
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
		const rows = prepareBlockRows(blocks, [mockExecuteTool], {
			isStreaming: true,
		});

		expect(
			rows.flatMap((row) => (row.type === "thinking" ? [row.isStreaming] : [])),
		).toEqual(streaming);
	});

	type Snapshot = { tools: MergedTool[]; isStreaming: boolean };
	it.each<[string, RenderBlock[], Snapshot, Snapshot, string[]]>([
		[
			"streaming ends as the last tool resolves",
			[
				{ type: "thinking", text: "plan" },
				{ type: "response", text: "searching", beforeProviderTool: true },
				{ type: "response", text: "found it" },
				{ type: "tool", id: "execute-1" },
				{ type: "thinking", text: "check" },
				{ type: "tool", id: "execute-2" },
				{ type: "thinking", text: "done" },
			],
			{ tools: [mockExecuteTool], isStreaming: true },
			{ tools: [mockExecuteTool, mockSecondExecuteTool], isStreaming: false },
			[],
		],
		[
			"the stream stops before a tool resolves",
			[
				{ type: "tool", id: "execute-1" },
				{ type: "thinking", text: "check" },
				{ type: "response", text: "found it" },
			],
			{ tools: [], isStreaming: true },
			{ tools: [], isStreaming: false },
			["execute-1"],
		],
		[
			"a tool resolves as a read that joins a group",
			[
				{ type: "tool", id: "read-1" },
				{ type: "tool", id: "read-2" },
				{ type: "thinking", text: "check" },
				{ type: "response", text: "found it" },
			],
			{ tools: [mockReadFileTool], isStreaming: true },
			{ tools: [mockReadFileTool, mockSecondReadFileTool], isStreaming: true },
			["read-2"],
		],
	])("keeps unique row keys when %s", (_, blocks, before, after, dropped) => {
		const keys = ({ tools, isStreaming }: Snapshot) =>
			prepareBlockRows(blocks, tools, { isStreaming }).map((row) => row.key);

		const afterKeys = keys(after);
		expect(afterKeys).toEqual(
			keys(before).filter((key) => !dropped.includes(key)),
		);
		expect(new Set(afterKeys).size).toBe(afterKeys.length);
	});
});
