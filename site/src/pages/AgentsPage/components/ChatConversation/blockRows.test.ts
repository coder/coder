import { describe, expect, it } from "vitest";
import { MockChatAttachment } from "#/testHelpers/chatEntities";
import { type BlockRow, prepareBlockRows } from "./blockRows";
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
const mockReportFile: RenderBlock = {
	...MockChatAttachment.file,
	name: "report.txt",
	file_id: "report",
};
const mockInlineFile: RenderBlock = {
	type: "file",
	media_type: "text/plain",
	data: "aGVsbG8=",
};
const mockOrdinalKeyShapedTool: MergedTool = {
	...mockExecuteTool,
	id: "thinking:0",
};
const mockFileKeyShapedTool: MergedTool = {
	...mockExecuteTool,
	id: `file:${MockChatAttachment.file.file_id}`,
};
const mockThirdReadFileTool: MergedTool = { ...mockReadFileTool, id: "read-3" };

describe("prepareBlockRows", () => {
	it("renders reads as groups, a placeholder for an unresolved tool, no rows for sources, and block-less tools last", () => {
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
			{ isStreaming: true },
		);

		expect(rows).toEqual([
			expect.objectContaining({
				type: "reads",
				tools: [mockReadFileTool, mockSecondReadFileTool],
			}),
			expect.objectContaining({
				type: "reads",
				tools: [mockThirdReadFileTool],
			}),
			expect.objectContaining({ type: "tool", tool: mockExecuteTool }),
			expect.objectContaining({
				type: "tool",
				tool: {
					id: "unresolved",
					name: "Tool",
					status: "running",
					isError: false,
				},
			}),
			expect.objectContaining({ type: "tool", tool: mockBlocklessTool }),
		]);
	});

	it.each<[string, RenderBlock]>([
		["a response", { type: "response", text: "middle" }],
		["another tool", { type: "tool", id: mockExecuteTool.id }],
		["an unresolved tool", { type: "tool", id: "missing" }],
	])("keeps reads separate across %s", (_, separator) => {
		const rows = prepareBlockRows(
			[
				{ type: "tool", id: mockReadFileTool.id },
				separator,
				{ type: "tool", id: mockSecondReadFileTool.id },
			],
			[mockReadFileTool, mockSecondReadFileTool, mockExecuteTool],
			{ isStreaming: false },
		);

		expect(rows.filter((row) => row.type === "reads")).toMatchObject([
			{ tools: [mockReadFileTool] },
			{ tools: [mockSecondReadFileTool] },
		]);
	});

	it("keys stored files by their file ID", () => {
		const keyOf = (file: RenderBlock) =>
			prepareBlockRows([file], [], { isStreaming: true })[0].key;

		expect(keyOf(MockChatAttachment.file)).not.toBe(keyOf(mockReportFile));
	});

	it("keeps a call ID shaped like another row's key unique", () => {
		const keys = prepareBlockRows(
			[
				{ type: "thinking", text: "plan" },
				{ type: "tool", id: mockOrdinalKeyShapedTool.id },
				mockInlineFile,
				{ type: "tool", id: mockFileKeyShapedTool.id },
				MockChatAttachment.file,
			],
			[mockOrdinalKeyShapedTool, mockFileKeyShapedTool],
			{ isStreaming: false },
		).map((row) => row.key);

		expect(new Set(keys).size).toBe(keys.length);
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
	])(
		"keeps unique row keys when %s",
		(_, blocks, before, after, droppedCallIDs) => {
			const rows = ({ tools, isStreaming }: Snapshot) =>
				prepareBlockRows(blocks, tools, { isStreaming });
			const isDropped = (row: BlockRow) =>
				row.type === "tool" && droppedCallIDs.includes(row.tool.id);

			const afterKeys = rows(after).map((row) => row.key);
			expect(afterKeys).toEqual(
				rows(before)
					.filter((row) => !isDropped(row))
					.map((row) => row.key),
			);
			expect(new Set(afterKeys).size).toBe(afterKeys.length);
		},
	);
});
