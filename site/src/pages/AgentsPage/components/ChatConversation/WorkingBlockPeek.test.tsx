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
		const list = screen.getByRole("list", { name: "Newest steps" });
		const labels = (rows: HTMLElement[]) => rows.map((row) => row.textContent);
		return {
			exposed: labels(within(list).queryAllByRole("listitem")),
			mounted: labels(
				within(list).queryAllByRole("listitem", { hidden: true }),
			),
		};
	};

	it.each([
		[
			["a", "b"],
			["a", "b"],
			["a", "b"],
		],
		[
			["a", "b", "c", "d"],
			["b", "c", "d"],
			["a", "b", "c", "d"],
		],
		[
			["a", "b", "c", "d", "e", "f", "g", "h"],
			["f", "g", "h"],
			["c", "d", "e", "f", "g", "h"],
		],
	])(
		"exposes the newest three of %j and keeps the three before them mounted for their slide",
		(ids, exposed, mounted) => {
			const label = (id: string) => `Ran echo ${id}`;

			expect(renderPeek(ids)).toEqual({
				exposed: exposed.map(label),
				mounted: mounted.map(label),
			});
		},
	);
});
