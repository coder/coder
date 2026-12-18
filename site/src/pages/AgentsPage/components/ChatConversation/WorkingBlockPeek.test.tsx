import { render, screen, within } from "@testing-library/react";
import { QueryClientProvider } from "react-query";
import { defaultUrlTransform } from "streamdown";
import { describe, expect, it } from "vitest";
import { preferenceSettingsKey } from "#/api/queries/users";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import type { StepListEnvironment } from "./MessageBlocks";
import {
	MockCollapsedStepsPreferences,
	MockWorkingBlock,
} from "./storyFixtures";
import type { TimelineRow } from "./timelineRows";
import type { MergedTool } from "./types";
import {
	getPeekAdvance,
	getPeekRows,
	type PeekRow,
	WorkingBlockPeek,
} from "./WorkingBlockPeek";
import type { WorkingBlock } from "./workingBlockGrouping";

const mockEnvironment: StepListEnvironment = {
	organizationId: "organization-id",
	subagentTitles: new Map(),
	subagentVariants: new Map(),
	urlTransform: defaultUrlTransform,
	mcpServers: [],
	hasUserResponseAfterAskQuestion: false,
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

const mockStep = (id: string): PeekRow => ({
	type: "step",
	key: `call:${id}`,
	row: { type: "tool", key: `call:${id}`, tool: mockTool(id) },
	environment: mockEnvironment,
	isStreaming: false,
});

describe("getPeekRows", () => {
	it("ends with Thinking while the live row shows it", () => {
		const rows = getPeekRows(
			mockLiveBlock,
			mockLiveRows,
			{
				blocks: [{ type: "tool", id: "a" }],
				tools: [mockTool("a")],
				status: { phase: "streaming", hasAccumulatedOutput: true },
			},
			() => mockEnvironment,
		);

		expect(rows?.map((row) => row.type)).toEqual(["step", "thinking"]);
	});

	it("leaves out a working block with no step to show", () => {
		const rows = getPeekRows(
			mockLiveBlock,
			mockLiveRows,
			{
				blocks: [{ type: "sources", sources: [] }],
				tools: [],
				status: { phase: "idle", hasAccumulatedOutput: true },
			},
			() => mockEnvironment,
		);

		expect(rows).toBeUndefined();
	});
});

const mockThinking: PeekRow = { type: "thinking", key: "live-activity" };

// The keys of space-separated step ids, oldest first; T is Thinking.
const mockPeekKeys = (ids: string) =>
	ids.split(" ").map((id) => (id === "T" ? mockThinking : mockStep(id)).key);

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
		["the newest row joins the group above it", "a b c d", "a b c", -1],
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
		const queryClient = createTestQueryClient();
		queryClient.setQueryDefaults(preferenceSettingsKey, {
			staleTime: Number.POSITIVE_INFINITY,
		});
		queryClient.setQueryData(
			preferenceSettingsKey,
			MockCollapsedStepsPreferences,
		);
		render(
			<QueryClientProvider client={queryClient}>
				<WorkingBlockPeek rows={ids.map(mockStep)} />
			</QueryClientProvider>,
		);
		return within(screen.getByRole("list", { name: "Newest steps" }))
			.getAllByRole("listitem")
			.map((row) => row.textContent);
	};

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
			expect(renderPeek(ids)).toEqual(exposed.map((id) => `Ran echo ${id}`));
		},
	);
});
