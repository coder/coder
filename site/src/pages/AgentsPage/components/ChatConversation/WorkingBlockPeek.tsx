import { cn } from "cn";
import { useState } from "react";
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
const PEEK_ROWS = VISIBLE_ROWS + 1;

const spacing = (units: number) => `calc(var(--spacing) * ${units})`;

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
 * The newest step rows of a working block, each with what `environmentOf`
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
	return peekRows.length > 0 ? peekRows.slice(-PEEK_ROWS) : undefined;
};

type WorkingBlockPeekProps = {
	rows: readonly PeekRow[];
	onExpand: () => void;
};

/**
 * Rows one line each in fixed slots, newest at the bottom. A row that arrives
 * slides in from below as the oldest slides out above. Clicking calls
 * onExpand.
 */
export const WorkingBlockPeek: React.FC<WorkingBlockPeekProps> = ({
	rows,
	onExpand,
}) => {
	const preferences = useQuery(preferenceSettings()).data;
	const [initialKeys] = useState(() => new Set(rows.map((row) => row.key)));
	const visibleRows = Math.min(rows.length, VISIBLE_ROWS);
	const firstSlot = visibleRows - rows.length;
	return (
		// A mouse shortcut: the summary row expands the block from the keyboard.
		// oxlint-disable-next-line jsx-a11y/click-events-have-key-events
		<div
			onClick={onExpand}
			className={cn(
				"relative cursor-pointer overflow-hidden",
				"transition-[height] duration-300 ease-[cubic-bezier(0.2,0.8,0.2,1)] motion-reduce:transition-none",
				// Rows fade in the unit of margin around their icon as they slide
				// past the edges. The two newest rows, 13 units from the bottom,
				// keep full contrast, so the top fade grows to cover a third row.
				"mask-[linear-gradient(to_top,transparent,black_var(--spacing),black_calc(var(--spacing)*13),transparent)]",
				"hover:[&_.text-content-secondary]:text-content-primary",
			)}
			style={{
				height: spacing(SUMMARY_GAP + visibleRows * ROW_PITCH - ROW_GAP),
			}}
		>
			<div className="absolute top-1.5 right-0 bottom-0 left-2 border-l">
				<ToolCall.OneLine>
					{rows.map((row, index) => {
						const slot = firstSlot + index;
						return (
							<div
								key={row.key}
								aria-hidden={slot < 0 || undefined}
								className={cn(
									"absolute top-0 right-0 left-4 h-6",
									"transition-transform duration-300 ease-[cubic-bezier(0.2,0.8,0.2,1)] motion-reduce:transition-none",
								)}
								style={{
									transform: `translateY(${spacing(slot * ROW_PITCH)})`,
								}}
							>
								<div
									className={cn(
										!initialKeys.has(row.key) &&
											"animate-in slide-in-from-bottom-8 duration-300 ease-[cubic-bezier(0.2,0.8,0.2,1)] motion-reduce:animate-none",
									)}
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
								</div>
							</div>
						);
					})}
				</ToolCall.OneLine>
			</div>
		</div>
	);
};
