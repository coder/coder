import { defaultUrlTransform } from "streamdown";
import { describe, expect, it } from "vitest";
import type { LiveStatusModel } from "./liveStatusModel";
import { MockWorkingBlock } from "./storyFixtures";
import type { MergedTool, RenderBlock } from "./types";
import { getPeekRows } from "./WorkingBlockPeek";
import type { WorkingBlock } from "./workingBlockGrouping";

const mockLiveBlock: WorkingBlock = {
	...MockWorkingBlock,
	state: "working",
	endedAt: undefined,
	slices: [
		{ rowIndex: 0, pieceRange: { start: 0, end: 1 }, key: "live-assistant" },
	],
};

const mockTool = (id: string, name: string): MergedTool => ({
	id,
	name,
	args: name === "read_file" ? { path: `${id}.ts` } : { command: `echo ${id}` },
	status: "completed",
	isError: false,
});

const peekRowsOf = (
	blocks: RenderBlock[],
	tools: MergedTool[],
	status: LiveStatusModel = { phase: "streaming", hasAccumulatedOutput: true },
) =>
	getPeekRows(
		mockLiveBlock,
		[{ type: "live", key: "live-assistant" }],
		{ blocks, tools, status },
		() => ({
			organizationId: "organization-id",
			subagentTitles: new Map(),
			subagentVariants: new Map(),
			urlTransform: defaultUrlTransform,
			mcpServers: [],
			hasUserResponseAfterAskQuestion: false,
		}),
	);

describe("getPeekRows", () => {
	it("ends with Thinking while the live row shows it", () => {
		expect(
			peekRowsOf([{ type: "tool", id: "a" }], [mockTool("a", "execute")])?.map(
				(row) => row.type,
			),
		).toEqual(["step", "thinking"]);
	});

	it("leaves out a working block with no step to show", () => {
		expect(
			peekRowsOf([{ type: "sources", sources: [] }], [], {
				phase: "idle",
				hasAccumulatedOutput: true,
			}),
		).toBeUndefined();
	});
});
