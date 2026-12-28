import { cn } from "cn";
import clamp from "lodash/clamp";
import { useLayoutEffect, useRef } from "react";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { ToolCall } from "../ChatElements/tools/ToolCall";
import { LiveActivitySlot } from "./AssistantOutput";
import {
	createRowKeys,
	isStepRow,
	prepareBlockRows,
	type StepBlockRow,
} from "./blockRows";
import type { LiveStatusModel } from "./liveStatusModel";
import { type StepListEnvironment, StepRow } from "./MessageBlocks";
import { shouldShowGenericThinking } from "./streamingActivity";
import type { TimelineRow } from "./timelineRows";
import type { MergedTool, RenderBlock } from "./types";
import { getSliceContent, type WorkingBlock } from "./workingBlockGrouping";

const VISIBLE_ROWS = 3;
const rowOffset = (rows: number) => `calc(var(--peek-pitch) * ${rows})`;

type LiveContent = {
	blocks: readonly RenderBlock[];
	tools: readonly MergedTool[];
	status: LiveStatusModel;
};

// Content keys all contain a colon, so this key is never a content key.
const liveActivity = { type: "activity", key: "live-activity" } as const;

type PeekRow = {
	row: StepBlockRow | typeof liveActivity;
	environment: StepListEnvironment & { isStreaming: boolean };
};

/** A peek keeps every key for slide continuity, but only mounts two windows. */
export type BlockPeek = {
	keys: readonly string[];
	mountedRows: readonly PeekRow[];
	visibleCount: number;
};

/** The newest steps of a working block, or undefined when it has no preview. */
export const getBlockPeek = (
	block: WorkingBlock,
	rows: readonly TimelineRow[],
	live: LiveContent,
	environmentOf: (row: TimelineRow) => StepListEnvironment,
): BlockPeek | undefined => {
	if (block.state !== "working") {
		return undefined;
	}

	const rowKeys = createRowKeys();
	const keys: string[] = [];
	const mountedRows: PeekRow[] = [];
	for (const { rowIndex, pieceRange } of block.slices) {
		const timelineRow = rows[rowIndex];
		const content =
			timelineRow.type === "live" ? live : timelineRow.entry.parsed;
		const { blocks, tools, endsRow } = getSliceContent(
			content.blocks,
			content.tools,
			{ pieceRange, hideAttachments: false },
		);
		const endsLiveRow = timelineRow.type === "live" && endsRow;
		const environment = {
			...environmentOf(timelineRow),
			isStreaming: endsLiveRow && live.status.phase === "streaming",
		};
		const append = (row: PeekRow["row"]) => {
			keys.push(row.key);
			mountedRows.push({ row, environment });
			if (mountedRows.length > 2 * VISIBLE_ROWS) {
				mountedRows.shift();
			}
		};

		for (const row of prepareBlockRows(blocks, tools, environment, rowKeys)) {
			if (isStepRow(row)) {
				append(row);
			}
		}
		if (
			endsLiveRow &&
			shouldShowGenericThinking({ liveStatus: live.status, blocks, tools })
		) {
			append(liveActivity);
		}
	}
	return keys.length > 0
		? { keys, mountedRows, visibleCount: Math.min(keys.length, VISIBLE_ROWS) }
		: undefined;
};

// Negative slots are above the visible window.
const slot = (index: number, rowsAfter: number) =>
	Math.min(index, VISIBLE_ROWS - 1 - rowsAfter);

/**
 * Slots to slide up, negative for down, or undefined if no step survives.
 * The newest surviving step anchors the slide so changes above it snap.
 */
export const getPeekAdvance = (
	previous: readonly string[],
	next: readonly string[],
): number | undefined => {
	const offset = next.at(-1) === liveActivity.key ? -2 : -1;
	const newestStep = next.at(offset);
	if (newestStep === undefined) {
		return undefined;
	}
	if (previous.at(offset) === newestStep) {
		return 0;
	}

	const previousIndexes = new Map(previous.map((key, index) => [key, index]));
	for (let index = next.length + offset; index >= 0; index--) {
		const previousIndex = previousIndexes.get(next[index]);
		if (previousIndex === undefined) {
			continue;
		}
		const previousTail = previous.length - previousIndex - 1;
		const before = slot(previousIndex, previousTail);
		// Apply changes above the anchor first. Only changes below it should slide.
		const snapped = slot(index, previousTail);
		const after = slot(index, next.length - index - 1);
		const start = clamp(
			before,
			Math.min(snapped, after),
			Math.max(snapped, after),
		);
		return start - after;
	}
	return undefined;
};

/** Shows the newest steps in one list so they slide together without overlapping. */
export const WorkingBlockPeek: React.FC<BlockPeek> = ({
	keys,
	mountedRows,
	visibleCount,
}) => {
	const reducedMotion = useMediaQuery("(prefers-reduced-motion: reduce)");
	const list = useRef<HTMLUListElement>(null);
	const previousKeys = useRef(keys);
	const from = useRef(0);
	const animation = useRef<Animation>(undefined);
	useLayoutEffect(() => {
		const advance = reducedMotion
			? undefined
			: getPeekAdvance(previousKeys.current, keys);
		previousKeys.current = keys;
		if (advance === undefined) {
			animation.current?.cancel();
			animation.current = undefined;
			return;
		}
		if (advance === 0 || !list.current) {
			return;
		}
		// With linear keyframes, eased progress gives the distance left in an
		// interrupted slide. Limit travel to the mounted rows above or one
		// empty slot below.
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
				{ transform: `translateY(${rowOffset(from.current)})` },
				{ transform: "none" },
			],
			{ duration: 300, easing: "cubic-bezier(0.2, 0.8, 0.2, 1)" },
		);
	}, [keys, reducedMotion]);

	const hiddenRowCount = mountedRows.length - visibleCount;
	const height = `calc(var(--peek-top) + ${rowOffset(visibleCount)} - var(--peek-gap))`;
	return (
		// The box takes its height at once, which the timeline lays out; the
		// clip inside eases to it, revealing a new row top-down.
		<div
			className={cn(
				"pointer-events-none overflow-hidden transition-none peer-hover/summary:[&_.text-content-secondary]:text-content-primary",
				"[--peek-top:--spacing(1.5)] [--peek-row:--spacing(6)] [--peek-gap:--spacing(2)]",
				"[--peek-pitch:calc(var(--peek-row)+var(--peek-gap))]",
			)}
			style={{ height }}
		>
			<div
				className={cn(
					"relative overflow-hidden transition-[height]",
					"duration-300 ease-[cubic-bezier(0.2,0.8,0.2,1)] motion-reduce:transition-none",
					// Keep the two newest rows at full contrast between edge fades.
					"mask-[linear-gradient(to_top,transparent,black_var(--spacing),black_calc(var(--spacing)*13),transparent)]",
				)}
				style={{ height }}
			>
				<div className="absolute top-(--peek-top) right-0 bottom-0 left-2 border-l">
					<ToolCall.OneLine>
						{/* The list keeps its own compositor layer: when a slide ends,
						    Chromium otherwise drops the layer and can paint the rows
						    blank for a frame while it redraws them. */}
						<ul
							ref={list}
							aria-label="Newest steps"
							className="m-0 flex list-none flex-col gap-(--peek-gap) p-0 pl-4 transition-none will-change-transform"
							style={{ marginTop: rowOffset(-hiddenRowCount) }}
						>
							{mountedRows.map(({ row, environment }, index) => (
								<li
									key={row.key}
									aria-hidden={index < hiddenRowCount || undefined}
									className="h-(--peek-row)"
								>
									{row.type === "activity" ? (
										<LiveActivitySlot interrupting={false} />
									) : (
										<StepRow row={row} environment={environment} />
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
