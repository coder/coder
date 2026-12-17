import { cn } from "cn";
import { useQuery } from "react-query";
import { preferenceSettings } from "#/api/queries/users";
import { ToolCall } from "../ChatElements/tools/ToolCall";
import { LiveActivitySlot } from "./AssistantOutput";
import { isStepRow, prepareSliceRows, type StepBlockRow } from "./blockRows";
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
	const sources = block.slices.map(({ rowIndex, pieceRange }) => {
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
		return {
			blocks,
			tools,
			timelineRow,
			isStreaming: liveStatus?.phase === "streaming",
			showsThinking:
				liveStatus !== undefined &&
				shouldShowGenericThinking({ liveStatus, blocks, tools }),
		};
	});
	const peekRows: PeekRow[] = prepareSliceRows(sources).flatMap(
		({ source, row }): PeekRow[] =>
			isStepRow(row)
				? [
						{
							type: "step",
							key: row.key,
							row,
							environment: environmentOf(source.timelineRow),
							isStreaming: source.isStreaming,
						},
					]
				: [],
	);
	if (sources.at(-1)?.showsThinking) {
		peekRows.push({ type: "thinking", key: THINKING_KEY });
	}
	return peekRows.length > 0 ? peekRows : undefined;
};

const getVisibleRowCount = (rows: readonly PeekRow[]) =>
	Math.min(rows.length, VISIBLE_ROWS);

/**
 * One key per row a block's peek shows, which sets its height: the keys lose
 * one exactly when the peek shrinks, and only gain keys as it grows.
 */
export const getPeekHeightKeys = (
	itemKey: string,
	rows: readonly PeekRow[] | undefined,
) =>
	Array.from(
		{ length: rows ? getVisibleRowCount(rows) : 0 },
		(_, slot) => `${itemKey}:peek:${slot}`,
	);

type WorkingBlockPeekProps = {
	rows: readonly PeekRow[];
};

/**
 * A block's newest rows, one line each, newest at the bottom. Rows sit at
 * their ordinals on one track, so rows that arrive together move as one and a
 * row that mounts lands in place. Older history that prepends rows shifts
 * every ordinal, so the track is keyed by the block's first row and remounts
 * in place.
 */
export const WorkingBlockPeek: React.FC<WorkingBlockPeekProps> = ({ rows }) => {
	const preferences = useQuery(preferenceSettings()).data;
	const visibleRows = getVisibleRowCount(rows);
	const first = rows.length - visibleRows;
	// The rows that slide out above stay mounted for the slide.
	const start = Math.max(0, first - VISIBLE_ROWS);
	const height = spacing(SUMMARY_GAP + visibleRows * ROW_PITCH - ROW_GAP);
	return (
		// The box takes its height at once, which the timeline lays out; the
		// clip inside eases to it, revealing a new row top-down.
		<div
			className="pointer-events-none overflow-hidden peer-hover/summary:[&_.text-content-secondary]:text-content-primary"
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
						<ul
							key={rows[0].key}
							aria-label="Newest steps"
							className={cn("m-0 list-none p-0 transition-transform", MOTION)}
							style={{
								transform: `translateY(${spacing(-first * ROW_PITCH)})`,
							}}
						>
							{rows.slice(start).map((row, index) => {
								const ordinal = start + index;
								return (
									<li
										key={row.key}
										aria-hidden={ordinal < first || undefined}
										className={cn(
											"absolute top-0 right-0 left-4 h-6 transition-transform",
											MOTION,
										)}
										style={{
											transform: `translateY(${spacing(ordinal * ROW_PITCH)})`,
										}}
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
								);
							})}
						</ul>
					</ToolCall.OneLine>
				</div>
			</div>
		</div>
	);
};
