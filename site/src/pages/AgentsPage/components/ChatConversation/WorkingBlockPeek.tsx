import { cn } from "cn";
import clamp from "lodash/clamp";
import { useLayoutEffect, useRef } from "react";
import { useQuery } from "react-query";
import { preferenceSettings } from "#/api/queries/users";
import { ToolCall } from "../ChatElements/tools/ToolCall";
import { LiveActivitySlot } from "./AssistantOutput";
import {
	createRowKeys,
	isStepRow,
	prepareBlockRows,
	type StepBlockRow,
} from "./blockRows";
import type { LiveStatusModel } from "./liveStatusModel";
import {
	getBlockRowEnvironment,
	type StepListEnvironment,
	StepRow,
} from "./MessageBlocks";
import { shouldShowGenericThinking } from "./streamingActivity";
import type { TimelineRow } from "./timelineRows";
import type { MergedTool, RenderBlock } from "./types";
import { getSliceContent, type WorkingBlock } from "./workingBlockGrouping";

// Spacing units, which size the expanded block's rows.
const ROW_HEIGHT = 6;
const ROW_GAP = 2;
const ROW_PITCH = ROW_HEIGHT + ROW_GAP;
const SUMMARY_GAP = 1.5;
const VISIBLE_ROWS = 3;

const spacing = (units: number) => `calc(var(--spacing) * ${units})`;

const MOTION =
	"duration-300 ease-[cubic-bezier(0.2,0.8,0.2,1)] motion-reduce:transition-none";

type LiveContent = {
	blocks: readonly RenderBlock[];
	tools: readonly MergedTool[];
	status: LiveStatusModel;
};

// Content keys all contain a colon, so this key is never a content key.
const THINKING_KEY = "live-activity";

/** A row of a block's peek: one of its steps, or the live turn's Thinking. */
export type PeekRow =
	| {
			type: "step";
			key: string;
			row: StepBlockRow;
			environment: StepListEnvironment;
			isStreaming: boolean;
	  }
	| { type: "thinking"; key: typeof THINKING_KEY };

/**
 * A working block's step rows from its start, each with what `environmentOf`
 * gives its timeline row, then Thinking while the live row shows it, or
 * undefined when there is no row.
 */
export const getPeekRows = (
	block: WorkingBlock,
	rows: readonly TimelineRow[],
	live: LiveContent,
	environmentOf: (row: TimelineRow) => StepListEnvironment,
): readonly PeekRow[] | undefined => {
	if (block.state !== "working") {
		return undefined;
	}

	const keys = createRowKeys();
	const peekRows: PeekRow[] = [];
	for (const [index, { rowIndex, pieceRange }] of block.slices.entries()) {
		const timelineRow = rows[rowIndex];
		const content =
			timelineRow.type === "live" ? live : timelineRow.entry.parsed;
		const { blocks, tools, endsRow } = getSliceContent(
			content.blocks,
			content.tools,
			{ pieceRange, hideAttachments: false },
		);
		const liveStatus =
			timelineRow.type === "live" && endsRow ? live.status : undefined;
		const isStreaming = liveStatus?.phase === "streaming";
		const environment = environmentOf(timelineRow);
		for (const row of prepareBlockRows(blocks, tools, { isStreaming }, keys)) {
			if (isStepRow(row)) {
				peekRows.push({
					type: "step",
					key: row.key,
					row,
					environment,
					isStreaming,
				});
			}
		}
		if (
			index === block.slices.length - 1 &&
			liveStatus !== undefined &&
			shouldShowGenericThinking({ liveStatus, blocks, tools })
		) {
			peekRows.push({ type: "thinking", key: THINKING_KEY });
		}
	}
	return peekRows.length > 0 ? peekRows : undefined;
};

/** How many of a block's rows its peek shows, which sets the peek's height. */
export const getVisiblePeekRows = (rows: readonly PeekRow[]) =>
	Math.min(rows.length, VISIBLE_ROWS);

const firstShown = (count: number) => Math.max(0, count - VISIBLE_ROWS);

/**
 * How many slots the peek's rows moved up between two renders, negative when
 * they moved down, or undefined when no row stays. It follows the survivor,
 * the newest step in the next rows that the previous rows hold. The
 * survivor's move is limited to between zero and the rows that the net change
 * after it pushed out of the top, so changes above it snap.
 */
export const getPeekAdvance = (
	previous: readonly string[],
	next: readonly string[],
): number | undefined => {
	const previousIndexes = new Map(previous.map((key, index) => [key, index]));
	for (let index = next.length - 1; index >= 0; index--) {
		const previousIndex = previousIndexes.get(next[index]);
		if (next[index] !== THINKING_KEY && previousIndex !== undefined) {
			const arrived = next.length - index - (previous.length - previousIndex);
			const push = firstShown(next.length) - firstShown(next.length - arrived);
			const movedUp =
				previousIndex -
				firstShown(previous.length) -
				(index - firstShown(next.length));
			return clamp(movedUp, Math.min(0, push), Math.max(0, push));
		}
	}
	return undefined;
};

type WorkingBlockPeekProps = {
	rows: readonly PeekRow[];
};

/**
 * A block's newest rows, one line each, newest at the bottom. Rows are laid
 * out in flow, so they never overlap; when they advance, the list slides from
 * where they were, and every other change snaps into place.
 */
export const WorkingBlockPeek: React.FC<WorkingBlockPeekProps> = ({ rows }) => {
	const preferences = useQuery(preferenceSettings()).data;
	const list = useRef<HTMLUListElement>(null);
	const rowKeys = JSON.stringify(rows.map((row) => row.key));
	const previousKeys = useRef(rowKeys);
	const from = useRef(0);
	const animation = useRef<Animation>(undefined);
	useLayoutEffect(() => {
		const previous: string[] = JSON.parse(previousKeys.current);
		const next: string[] = JSON.parse(rowKeys);
		const advance = getPeekAdvance(previous, next);
		previousKeys.current = rowKeys;
		if (advance === undefined) {
			animation.current?.cancel();
			return;
		}
		if (
			advance === 0 ||
			!list.current ||
			window.matchMedia("(prefers-reduced-motion: reduce)").matches
		) {
			return;
		}
		// A slide never starts with more than one empty slot. An arrival can
		// use the rows rendered above the window, but a departure starts with
		// the departed rows' slots empty, so the distance on screen stays
		// within -1 and VISIBLE_ROWS and the rest snaps. The easing is on the
		// timing and the keyframes are linear, so the progress gives the
		// distance left.
		const progress =
			animation.current?.effect?.getComputedTiming().progress ?? 1;
		from.current = clamp(
			from.current * (1 - progress) + advance,
			-1,
			VISIBLE_ROWS,
		);
		animation.current?.cancel();
		animation.current = list.current.animate(
			[
				{ transform: `translateY(${spacing(from.current * ROW_PITCH)})` },
				{ transform: "none" },
			],
			{ duration: 300, easing: "cubic-bezier(0.2, 0.8, 0.2, 1)" },
		);
	}, [rowKeys]);
	const visibleRows = getVisiblePeekRows(rows);
	// Keep one extra window mounted for rows sliding out above the peek.
	const mountedRows = rows.slice(-2 * VISIBLE_ROWS);
	const hiddenRows = mountedRows.length - visibleRows;
	const height = spacing(SUMMARY_GAP + visibleRows * ROW_PITCH - ROW_GAP);
	return (
		// The box takes its height at once, which the timeline lays out; the
		// clip inside eases to it, revealing a new row top-down.
		<div
			className="pointer-events-none overflow-hidden transition-none peer-hover/summary:[&_.text-content-secondary]:text-content-primary"
			style={{ height }}
		>
			<div
				className={cn(
					"relative overflow-hidden transition-[height]",
					MOTION,
					// Rows fade in the unit of margin around their icon as they
					// slide past the edges. The two newest rows, 13 units from the
					// bottom, keep full contrast, so the top fade covers a third.
					"mask-[linear-gradient(to_top,transparent,black_var(--spacing),black_calc(var(--spacing)*13),transparent)]",
				)}
				style={{ height }}
			>
				<div className="absolute top-1.5 right-0 bottom-0 left-2 border-l">
					<ToolCall.OneLine>
						{/* The list keeps its own compositor layer: when a slide ends,
						    Chromium otherwise drops the layer and can paint the rows
						    blank for a frame while it redraws them. */}
						<ul
							ref={list}
							aria-label="Newest steps"
							className="m-0 flex list-none flex-col gap-2 p-0 pl-4 transition-none will-change-transform"
							style={{ marginTop: spacing(-hiddenRows * ROW_PITCH) }}
						>
							{mountedRows.map((row, index) => (
								<li
									key={row.key}
									aria-hidden={index < hiddenRows || undefined}
									className="h-6"
								>
									{row.type === "step" ? (
										<StepRow
											row={row.row}
											environment={getBlockRowEnvironment(
												row.environment,
												row.isStreaming,
												preferences,
											)}
										/>
									) : (
										<LiveActivitySlot interrupting={false} />
									)}
								</li>
							))}
						</ul>
					</ToolCall.OneLine>
				</div>
			</div>
		</div>
	);
};
