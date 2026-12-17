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
	it.each(["execute", "read_file"])(
		"starts a new Thinking row after each %s call",
		(name) => {
			const first = peekRowsOf(
				[{ type: "tool", id: "a" }],
				[mockTool("a", name)],
			);
			const second = peekRowsOf(
				[
					{ type: "tool", id: "a" },
					{ type: "tool", id: "b" },
				],
				[mockTool("a", name), mockTool("b", name)],
			);

			expect([first?.at(-1)?.row.type, second?.at(-1)?.row.type]).toEqual([
				"activity",
				"activity",
			]);
			expect(second?.at(-1)?.row.key).not.toBe(first?.at(-1)?.row.key);
		},
	);

	it("leaves out a working block with no step to show", () => {
		expect(
			peekRowsOf([{ type: "sources", sources: [] }], [], {
				phase: "idle",
				hasAccumulatedOutput: true,
			}),
		).toBeUndefined();
	});
});
