import { describe, expect, it } from "vitest";
import { MockChatAttachment } from "#/testHelpers/chatEntities";
import {
	type BlockRow,
	type BlockRowSource,
	prepareBlockRows,
	prepareSliceRows,
} from "./blockRows";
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
const mockOccurrenceKeyShapedTool: MergedTool = {
	...mockExecuteTool,
	id: `1:${mockExecuteTool.id}`,
};
const mockSuffixKeyShapedTool: MergedTool = {
	...mockExecuteTool,
	id: `${mockExecuteTool.id}#1`,
};
const mockThirdExecuteTool: MergedTool = {
	...mockExecuteTool,
	id: "execute-3",
};

const mockThinkingBlock: RenderBlock = { type: "thinking", text: "plan" };
const mockResponseBlock: RenderBlock = { type: "response", text: "found it" };
const mockExecuteBlock: RenderBlock = { type: "tool", id: "execute-1" };
const mockSecondExecuteBlock: RenderBlock = { type: "tool", id: "execute-2" };
const mockThirdExecuteBlock: RenderBlock = { type: "tool", id: "execute-3" };
const mockReadFileBlock: RenderBlock = { type: "tool", id: "read-1" };
const mockSecondReadFileBlock: RenderBlock = { type: "tool", id: "read-2" };

const mockStepSource: BlockRowSource = {
	blocks: [mockThinkingBlock, mockExecuteBlock, mockThinkingBlock],
	tools: [mockExecuteTool],
	isStreaming: false,
};
const mockOlderSource: BlockRowSource = {
	blocks: [mockThinkingBlock, mockThirdExecuteBlock, mockThinkingBlock],
	tools: [mockThirdExecuteTool],
	isStreaming: false,
};
const mockLiveBlocks: RenderBlock[] = [
	mockThinkingBlock,
	mockSecondExecuteBlock,
	mockThinkingBlock,
	mockResponseBlock,
];
const mockLiveSource: BlockRowSource = {
	blocks: mockLiveBlocks,
	tools: [],
	isStreaming: true,
};
const mockPersistedSource: BlockRowSource = {
	blocks: mockLiveBlocks,
	tools: [mockSecondExecuteTool],
	isStreaming: false,
};
const mockSettledFileSource: BlockRowSource = {
	blocks: [mockStoredFile, mockThinkingBlock],
	tools: [],
	isStreaming: false,
};
const mockStreamingFileSource: BlockRowSource = {
	...mockSettledFileSource,
	isStreaming: true,
};
const mockSplitBlocks: RenderBlock[] = [
	mockThinkingBlock,
	mockExecuteBlock,
	mockResponseBlock,
	MockChatAttachment.file,
	mockThinkingBlock,
	mockReadFileBlock,
	mockSecondReadFileBlock,
	mockThinkingBlock,
	mockExecuteBlock,
	mockSecondExecuteBlock,
	mockThinkingBlock,
];
const mockSplitTools: MergedTool[] = [
	mockExecuteTool,
	mockSecondExecuteTool,
	mockReadFileTool,
	mockSecondReadFileTool,
];

const keysOf = (sources: readonly BlockRowSource[]) =>
	prepareSliceRows(sources).map(({ row }) => row.key);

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

	it("keys stored files by their file ID", () => {
		const keyOf = (file: RenderBlock) =>
			prepareBlockRows([file], [], { isStreaming: true })[0].key;

		expect(keyOf(MockChatAttachment.file)).not.toBe(keyOf(mockReportFile));
	});

	it("keeps reused call IDs and call IDs shaped like another row's key unique", () => {
		const keys = prepareBlockRows(
			[
				{ type: "thinking", text: "plan" },
				{ type: "tool", id: mockOrdinalKeyShapedTool.id },
				mockInlineFile,
				{ type: "tool", id: mockFileKeyShapedTool.id },
				MockChatAttachment.file,
				{ type: "tool", id: mockExecuteTool.id },
				{ type: "tool", id: mockExecuteTool.id },
				{ type: "tool", id: mockOccurrenceKeyShapedTool.id },
				{ type: "tool", id: mockSuffixKeyShapedTool.id },
			],
			[
				mockOrdinalKeyShapedTool,
				mockFileKeyShapedTool,
				mockExecuteTool,
				mockOccurrenceKeyShapedTool,
				mockSuffixKeyShapedTool,
			],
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

describe("prepareSliceRows", () => {
	it("pairs each row with its source, streams each source by its own flag, and keys a repeated file apart", () => {
		const rows = prepareSliceRows([
			mockSettledFileSource,
			mockStreamingFileSource,
		]);

		expect(rows).toMatchObject([
			{ source: mockSettledFileSource, row: { type: "file" } },
			{
				source: mockSettledFileSource,
				row: { type: "thinking", isStreaming: false },
			},
			{ source: mockStreamingFileSource, row: { type: "file" } },
			{
				source: mockStreamingFileSource,
				row: { type: "thinking", isStreaming: true },
			},
		]);
		expect(rows[0].row.key).not.toBe(rows[2].row.key);
	});

	it("keeps every key when the live slice persists", () => {
		expect(keysOf([mockStepSource, mockPersistedSource])).toEqual(
			keysOf([mockStepSource, mockLiveSource]),
		);
	});

	it("keeps every key of later sources when an older source is prepended, except rows before the first tool block", () => {
		const before = keysOf([mockStepSource, mockLiveSource]);
		const after = keysOf([mockOlderSource, mockStepSource, mockLiveSource]);
		const later = after.slice(after.length - before.length);
		const leading = mockStepSource.blocks.indexOf(mockExecuteBlock);

		expect(later.slice(leading)).toEqual(before.slice(leading));
		expect(later.slice(0, leading)).not.toEqual(before.slice(0, leading));
	});

	it.each([0, 1, 2, 3, 4, 5, 7, 8, 9, 10, 11])(
		"keeps every key when the blocks split into two sources before block %i",
		(index) => {
			const sourceOf = (blocks: RenderBlock[]): BlockRowSource => ({
				blocks,
				tools: mockSplitTools.filter((tool) =>
					blocks.some((block) => block.type === "tool" && block.id === tool.id),
				),
				isStreaming: false,
			});

			expect(
				keysOf([
					sourceOf(mockSplitBlocks.slice(0, index)),
					sourceOf(mockSplitBlocks.slice(index)),
				]),
			).toEqual(keysOf([sourceOf(mockSplitBlocks)]));
		},
	);

	it("keeps later keys when a source gains a block-less tool", () => {
		const withBlocklessTool: BlockRowSource = {
			...mockStepSource,
			tools: [...mockStepSource.tools, mockBlocklessTool],
		};

		expect(keysOf([withBlocklessTool, mockLiveSource]).slice(-4)).toEqual(
			keysOf([mockStepSource, mockLiveSource]).slice(-4),
		);
	});

	it("gives unique keys when a call ID is reused in a later source", () => {
		const keys = keysOf([mockStepSource, mockStepSource]);

		expect(new Set(keys).size).toBe(keys.length);
	});
});
