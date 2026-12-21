import { act, render, screen, within } from "@testing-library/react";
import { defaultUrlTransform } from "streamdown";
import { describe, expect, it, vi } from "vitest";
import type { StepListEnvironment } from "./MessageBlocks";
import { buildDisplayMessages } from "./messageHelpers";
import { parseMessagesWithMergedTools } from "./messageParsing";
import { MockWorkingBlock, MockWorkingMessages } from "./storyFixtures";
import { assignTimelineRows, type TimelineRow } from "./timelineRows";
import type { MergedTool } from "./types";
import {
	getBlockPeek,
	getPeekAdvance,
	WorkingBlockPeek,
} from "./WorkingBlockPeek";
import type { WorkingBlock } from "./workingBlockGrouping";

const mockEnvironment: StepListEnvironment = {
	organizationId: "organization-id",
	subagentTitles: new Map(),
	subagentVariants: new Map(),
	urlTransform: defaultUrlTransform,
	mcpServers: [],
};

const mockLiveBlock: WorkingBlock = {
	...MockWorkingBlock,
	state: "working",
	endedAt: undefined,
	slices: [
		{ rowIndex: 0, pieceRange: { start: 0, end: 1 }, key: "live-assistant" },
	],
};

const mockLiveRows: TimelineRow[] = [{ type: "live", key: "live-assistant" }];

const mockTool = (id: string): MergedTool => ({
	id,
	name: "execute",
	args: { command: `echo ${id}` },
	status: "completed",
	isError: false,
});

const mockToolPeek = (ids: readonly string[]) =>
	getBlockPeek(
		mockLiveBlock,
		mockLiveRows,
		{
			blocks: ids.map((id) => ({ type: "tool", id })),
			tools: ids.map(mockTool),
			status: { phase: "idle", hasAccumulatedOutput: true },
		},
		() => mockEnvironment,
	);

// The keys of space-separated step ids, oldest first; T is Thinking.
const mockPeekKeys = (ids: string) =>
	ids.split(" ").map((id) => (id === "T" ? "live-activity" : `call:${id}`));

describe("getBlockPeek", () => {
	it("keeps one window of outgoing rows above the three visible steps", () => {
		const peek = mockToolPeek(["a", "b", "c", "d", "e", "f", "g", "h"]);
		expect(peek?.visibleCount).toBe(3);
		expect(peek?.mountedRows.map(({ row }) => row.key)).toEqual(
			mockPeekKeys("c d e f g h"),
		);
	});

	it("distinguishes reused call IDs across persisted and live steps before Thinking", () => {
		const entries = parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 3),
		);
		const reusedId = entries[1].parsed.tools[0].id;
		const peek = getBlockPeek(
			{ ...mockLiveBlock, slices: MockWorkingBlock.slices },
			assignTimelineRows(buildDisplayMessages(entries), true),
			{
				blocks: [{ type: "tool", id: reusedId }],
				tools: [mockTool(reusedId)],
				status: { phase: "streaming", hasAccumulatedOutput: true },
			},
			() => mockEnvironment,
		);

		expect(peek?.mountedRows.map(({ row }) => row.type)).toEqual([
			"tool",
			"tool",
			"activity",
		]);
		expect(peek?.keys[0]).not.toBe(peek?.keys[1]);
	});

	it("leaves out a working block with no step to show", () => {
		const peek = getBlockPeek(
			mockLiveBlock,
			mockLiveRows,
			{
				blocks: [{ type: "sources", sources: [] }],
				tools: [],
				status: { phase: "idle", hasAccumulatedOutput: true },
			},
			() => mockEnvironment,
		);

		expect(peek).toBeUndefined();
	});
});

describe("getPeekAdvance", () => {
	it.each([
		["a second row arrives", "a", "a b", 0],
		["a third row arrives", "a b", "a b c", 0],
		["two rows arrive after two", "a b", "a b c d", 1],
		["two rows arrive after three", "a b c", "a b c d e", 2],
		["three rows arrive after one", "a", "a b c d", 1],
		[
			"seventeen rows arrive after three",
			"a b c",
			"a b c d e f g h i j k l m n o p q r s t",
			17,
		],
		["a row arrives above Thinking", "a b T", "a b c T", 1],
		["Thinking appears in a full peek", "a b c", "a b c T", 1],
		["a row replaces Thinking", "a b c T", "a b c d", 0],
		["Thinking leaves", "a b c T", "a b c", -1],
		["two rows merge", "a b c d e f g h", "a b c d e fg h", 0],
		["two rows merge as one arrives", "a b c d e f g h", "a b c d e fg h i", 1],
		[
			"the newest read joins the group above it in a full peek",
			"a b c g r",
			"a b c g",
			-1,
		],
		["four rows leave after the newest kept", "a b c d e f g", "a b c", -4],
		["two of three rows merge as one arrives", "a b c", "ab c d", 0],
		["two of three rows merge", "a b c", "ab c", 0],
		["the middle of three rows leaves", "a b c", "a c", 0],
		["the older of two rows leaves", "a b", "b", 0],
		["Thinking replaces the middle of three rows", "a b c", "a c T", 0],
		["a row resolves to nothing", "a b c d e", "a b d e", 0],
		["older rows load", "c d e", "a b c d e", 0],
		["older rows load above Thinking", "c d T", "a b c d T", 0],
		["older rows load as a row arrives", "c d", "a b c d e", 0],
		["older rows load as Thinking leaves", "c d T", "a b c d", -1],
		// The old C takes a new key and the loaded one takes its key.
		["an older row takes a newer row's key", "a b c", "c a b c1", 0],
		["an older row loads under three", "b", "a b", 0],
		["no row stays", "a b T", "c d T", undefined],
	])("%s: %j to %j advances %s", (_, previous, next, advance) => {
		expect(getPeekAdvance(mockPeekKeys(previous), mockPeekKeys(next))).toBe(
			advance,
		);
	});
});

describe("WorkingBlockPeek", () => {
	const renderPeek = (ids: readonly string[]) => {
		const peek = (steps: readonly string[]) => {
			const preview = mockToolPeek(steps);
			return preview && <WorkingBlockPeek {...preview} />;
		};
		const { rerender } = render(peek(ids));
		return {
			list: screen.getByRole("list", { name: "Newest steps" }),
			update: (steps: readonly string[]) => rerender(peek(steps)),
		};
	};

	it("continues a slide through rerenders, interrupts on arrival and cancels when no step survives", () => {
		const { list, update } = renderPeek(["a", "b", "c"]);
		const cancel = vi.fn();
		list.animate = vi.fn().mockReturnValue({
			cancel,
			effect: { getComputedTiming: () => ({ progress: 0.5 }) },
		});

		update(["a", "b", "c", "d"]);
		update(["a", "b", "c", "d"]);
		expect(list.animate).toHaveBeenCalledOnce();
		expect(cancel).not.toHaveBeenCalled();

		// The prepended step is the only survivor and moves two slots up, past the mounted rows.
		update(["new", "a", "b", "c", "d"]);
		update(["new", "e", "f", "g", "h", "i", "j"]);
		expect(cancel).toHaveBeenCalledOnce();
		expect(list.animate).toHaveBeenLastCalledWith(
			[
				{ transform: "translateY(calc(var(--peek-pitch) * 2.5))" },
				{ transform: "none" },
			],
			expect.anything(),
		);

		update(["x", "y", "z"]);
		expect(cancel).toHaveBeenCalledTimes(2);
		expect(list.animate).toHaveBeenCalledTimes(2);
	});

	it("stops an active slide when reduced motion is enabled", ({
		onTestFinished,
	}) => {
		const motion = Object.assign(new EventTarget(), { matches: false });
		vi.stubGlobal("matchMedia", () => motion);
		onTestFinished(() => {
			vi.unstubAllGlobals();
		});
		const { list, update } = renderPeek(["a", "b", "c"]);
		const cancel = vi.fn();
		list.animate = vi.fn().mockReturnValue({ cancel });
		update(["a", "b", "c", "d"]);

		motion.matches = true;
		act(() => {
			motion.dispatchEvent(new Event("change"));
		});
		expect(cancel).toHaveBeenCalledOnce();
		update(["a", "b", "c", "d", "e"]);
		expect(list.animate).toHaveBeenCalledOnce();
	});

	it.each([
		[
			["a", "b"],
			["a", "b"],
		],
		[
			["a", "b", "c", "d", "e", "f", "g", "h"],
			["f", "g", "h"],
		],
	])(
		"hides all but the newest three of %j from assistive technology",
		(ids, exposed) => {
			const { list } = renderPeek(ids);
			const steps = within(list).getAllByRole("listitem");
			expect(steps.map((row) => row.textContent)).toEqual(
				exposed.map((id) => `Ran echo ${id}`),
			);
		},
	);
});
