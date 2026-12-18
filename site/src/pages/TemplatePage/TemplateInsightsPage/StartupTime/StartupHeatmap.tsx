import { cn } from "cn";
import { Grid3x3Icon, XIcon } from "lucide-react";
import { useState } from "react";
import { Button } from "#/components/Button/Button";
import { Chip, Eyebrow, GlanceCard } from "./StartupTimeParts";
import type { Slot } from "./startupTimeInsights";
import {
	DAY_LABELS,
	formatDuration,
	formatSlot,
	type HeatmapCell,
	type HeatmapMetric,
	heatmapValue,
} from "./startupTimeStats";

type MetricDefinition = {
	eyebrow: string;
	label: string;
	title: string;
	description: string;
	low: string;
	high: string;
	/** Label for the cell the callout shows when nothing is selected. */
	hottest: string;
};

export const HEATMAP_METRICS: Record<HeatmapMetric, MetricDefinition> = {
	typical: {
		eyebrow: "When it's slow",
		label: "Typical",
		title: "Typical startup by day and hour",
		description:
			"Each square is one hour of the week, in your time zone. Brighter means people waited longer.",
		low: "Faster",
		high: "Slower",
		hottest: "Slowest hour",
	},
	slow: {
		eyebrow: "When it's slow",
		label: "Slow",
		title: "Slow starts by day and hour",
		description:
			"The slowest 1 in 10 starts for each hour of the week. Brighter means slower.",
		low: "Faster",
		high: "Slower",
		hottest: "Slowest hour",
	},
	starts: {
		eyebrow: "When it's busy",
		label: "Starts",
		title: "Workspace starts by day and hour",
		description:
			"How many starts each hour of the week had. Busy hours are where queues build up.",
		low: "Fewer",
		high: "More",
		hottest: "Busiest hour",
	},
	failed: {
		eyebrow: "When it fails",
		label: "Failed",
		title: "Failed starts by day and hour",
		description:
			"Starts that never became ready. Red squares show when failures happened.",
		low: "None",
		high: "More",
		hottest: "Most failures",
	},
};

const METRIC_ORDER: readonly HeatmapMetric[] = [
	"typical",
	"slow",
	"starts",
	"failed",
];

const HOURS = Array.from({ length: 24 }, (_, hour) => hour);

const HOUR_LABELS: Record<number, string> = {
	0: "12 AM",
	6: "6 AM",
	12: "12 PM",
	18: "6 PM",
};

const NEUTRAL_STEPS = [12, 30, 56, 92];
const FAILED_STEPS = [40, 60, 80, 100];

const levelColor = (metric: HeatmapMetric, level: number) => {
	if (level === 0) {
		return "hsl(var(--surface-quaternary) / 0.55)";
	}
	const failed = metric === "failed";
	const percent = (failed ? FAILED_STEPS : NEUTRAL_STEPS)[level - 1];
	const color = failed ? "--highlight-red" : "--content-primary";
	return `color-mix(in oklab, hsl(var(${color})) ${percent}%, hsl(var(--surface-tertiary)))`;
};

/** Splits non-empty cells into four steps, so one odd hour can't wash out the rest. */
const levelsFor = (cells: readonly HeatmapCell[], metric: HeatmapMetric) => {
	const values = cells
		.map((cell) => (cell.count > 0 ? heatmapValue(cell, metric) : undefined))
		.filter((value): value is number => value !== undefined && value > 0)
		.sort((a, b) => a - b);
	const low = metric === "starts" || metric === "failed" ? 0 : (values[0] ?? 0);
	const high = values[Math.floor((values.length - 1) * 0.95)] ?? 0;
	return (cell: HeatmapCell): number | undefined => {
		if (cell.count === 0) {
			return undefined;
		}
		const value = heatmapValue(cell, metric);
		if (value === undefined || value <= 0) {
			return 0;
		}
		if (high <= low) {
			return 4;
		}
		const position = Math.min(1, Math.max(0, (value - low) / (high - low)));
		return 1 + Math.min(3, Math.floor(position * 4));
	};
};

type StartupHeatmapProps = {
	id: string;
	cells: readonly HeatmapCell[];
	metric: HeatmapMetric;
	onMetricChange: (metric: HeatmapMetric) => void;
	headline: string;
	pinned: Slot | undefined;
	onPin: (slot: Slot | undefined) => void;
	onShowStarts: (slot: Slot) => void;
};

export const StartupHeatmap: React.FC<StartupHeatmapProps> = ({
	id,
	cells,
	metric,
	onMetricChange,
	headline,
	pinned,
	onPin,
	onShowStarts,
}) => {
	const [hovered, setHovered] = useState<Slot>();
	const definition = HEATMAP_METRICS[metric];
	const levelOf = levelsFor(cells, metric);
	const hottest = cells
		.filter((cell) => cell.count >= 3 || metric === "failed")
		.reduce<HeatmapCell | undefined>((best, cell) => {
			const value = heatmapValue(cell, metric) ?? 0;
			if (value <= 0) {
				return best;
			}
			return !best || value > (heatmapValue(best, metric) ?? 0) ? cell : best;
		}, undefined);
	const focus = pinned ?? hovered;
	const shown = focus ? cells[focus.day * 24 + focus.hour] : hottest;

	return (
		<GlanceCard id={id} className="flex h-full scroll-mt-24 flex-col gap-4">
			<div className="flex flex-wrap items-start justify-between gap-4">
				<div className="flex flex-col gap-2">
					<Eyebrow>{definition.eyebrow}</Eyebrow>
					<div className="flex items-center gap-2 text-base font-medium text-content-primary">
						<Grid3x3Icon className="size-icon-sm text-content-secondary" />
						{definition.title}
					</div>
					<p className="m-0 max-w-xl text-xs text-content-secondary">
						{definition.description}
					</p>
				</div>
				<div className="flex flex-col items-end gap-2">
					<span
						className={cn(
							"font-mono text-3xl leading-none tracking-tight tabular-nums",
							metric === "failed"
								? "text-content-destructive"
								: "text-content-primary",
						)}
					>
						{headline}
					</span>
					<fieldset
						aria-label="Heatmap metric"
						className="m-0 flex gap-0.5 rounded-md border border-solid border-border bg-surface-primary p-0.5"
					>
						{METRIC_ORDER.map((value) => (
							<button
								key={value}
								type="button"
								aria-pressed={metric === value}
								onClick={() => onMetricChange(value)}
								className={cn(
									"cursor-pointer rounded-sm border-none px-2 py-0.5 font-mono text-2xs",
									metric === value
										? "bg-surface-tertiary text-content-primary"
										: "bg-transparent text-content-secondary hover:text-content-primary",
								)}
							>
								{HEATMAP_METRICS[value].label}
							</button>
						))}
					</fieldset>
				</div>
			</div>

			<div
				className="grid gap-[3px]"
				style={{ gridTemplateColumns: "2.5rem repeat(24, minmax(0, 1fr))" }}
				onMouseLeave={() => setHovered(undefined)}
			>
				{DAY_LABELS.map((dayLabel, day) => (
					<HeatmapRow
						key={dayLabel}
						day={day}
						dayLabel={dayLabel}
						cells={cells.slice(day * 24, day * 24 + 24)}
						metric={metric}
						levelOf={levelOf}
						pinned={pinned}
						hovered={hovered}
						onHover={setHovered}
						onPin={onPin}
					/>
				))}
				<span />
				{HOURS.map((hour) => (
					<span
						key={hour}
						className="overflow-visible whitespace-nowrap pt-1 font-mono text-2xs text-content-secondary"
					>
						{HOUR_LABELS[hour] ?? ""}
					</span>
				))}
			</div>

			<div className="flex flex-wrap items-center justify-between gap-3">
				<Legend metric={metric} low={definition.low} high={definition.high} />
				{pinned && (
					<span className="font-mono text-xs text-content-secondary">
						Selected {formatSlot(pinned.day, pinned.hour)}
					</span>
				)}
			</div>

			{shown && shown.count > 0 ? (
				<SlotCallout
					cell={shown}
					label={
						focus
							? formatSlot(shown.day, shown.hour)
							: `${definition.hottest}: ${formatSlot(shown.day, shown.hour)}`
					}
					pinned={Boolean(pinned)}
					onShowStarts={() =>
						onShowStarts({ day: shown.day, hour: shown.hour })
					}
					onClear={() => onPin(undefined)}
				/>
			) : (
				<div className="flex min-h-[86px] items-center rounded-md border border-dashed border-border px-4 py-3 text-xs text-content-secondary">
					{focus ? "No starts in this hour." : "No starts to show yet."}
				</div>
			)}
		</GlanceCard>
	);
};

const HeatmapRow: React.FC<{
	day: number;
	dayLabel: string;
	cells: readonly HeatmapCell[];
	metric: HeatmapMetric;
	levelOf: (cell: HeatmapCell) => number | undefined;
	pinned: Slot | undefined;
	hovered: Slot | undefined;
	onHover: (slot: Slot) => void;
	onPin: (slot: Slot | undefined) => void;
}> = ({
	day,
	dayLabel,
	cells,
	metric,
	levelOf,
	pinned,
	hovered,
	onHover,
	onPin,
}) => (
	<>
		<span className="flex items-center font-mono text-2xs text-content-secondary">
			{dayLabel}
		</span>
		{cells.map((cell) => {
			const level = levelOf(cell);
			const isPinned = pinned?.day === day && pinned.hour === cell.hour;
			const isHovered = hovered?.day === day && hovered.hour === cell.hour;
			return (
				<button
					key={cell.hour}
					type="button"
					aria-pressed={isPinned}
					aria-label={`${formatSlot(day, cell.hour)}: ${cell.count} starts${cell.count > 0 ? `, typical ${formatDuration(cell.typicalMs)}, ${cell.failed} failed` : ""}`}
					onMouseEnter={() => onHover({ day, hour: cell.hour })}
					onFocus={() => onHover({ day, hour: cell.hour })}
					onClick={() => onPin(isPinned ? undefined : { day, hour: cell.hour })}
					className={cn(
						"aspect-square w-full min-w-0 cursor-pointer rounded-[2px] border-none p-0 outline-none transition-shadow focus-visible:ring-2 focus-visible:ring-content-link",
						level === undefined && "bg-surface-tertiary",
						isPinned
							? "relative z-10 ring-2 ring-content-primary ring-offset-2 ring-offset-surface-secondary"
							: isHovered && "ring-1 ring-content-secondary",
					)}
					style={
						level === undefined
							? undefined
							: { backgroundColor: levelColor(metric, level) }
					}
				/>
			);
		})}
	</>
);

const Legend: React.FC<{
	metric: HeatmapMetric;
	low: string;
	high: string;
}> = ({ metric, low, high }) => (
	<div className="flex items-center gap-1.5 font-mono text-xs text-content-secondary">
		<span className="mr-1 flex items-center gap-1.5">
			<span className="size-2.5 rounded-[2px] bg-surface-tertiary" />
			No starts
		</span>
		{low}
		{[1, 2, 3, 4].map((level) => (
			<span
				key={level}
				className="size-2.5 rounded-[2px]"
				style={{ backgroundColor: levelColor(metric, level) }}
			/>
		))}
		{high}
	</div>
);

const SlotCallout: React.FC<{
	cell: HeatmapCell;
	label: string;
	pinned: boolean;
	onShowStarts: () => void;
	onClear: () => void;
}> = ({ cell, label, pinned, onShowStarts, onClear }) => (
	<div className="flex min-h-[86px] flex-wrap items-center justify-between gap-3 rounded-md border border-solid border-border bg-surface-primary px-4 py-3">
		<div className="flex min-w-0 flex-col gap-2">
			<div className="text-sm text-content-primary">
				{label}{" "}
				<span className="ml-1 text-content-secondary">
					{cell.count} {cell.count === 1 ? "start" : "starts"}
				</span>
			</div>
			<div className="flex flex-wrap gap-1.5">
				<Chip>typical {formatDuration(cell.typicalMs)}</Chip>
				<Chip>slow {formatDuration(cell.slowMs)}</Chip>
				{cell.failed > 0 && <Chip tone="error">{cell.failed} failed</Chip>}
				{cell.queueAverageMs !== undefined && cell.queueAverageMs >= 10_000 && (
					<Chip>waited {formatDuration(cell.queueAverageMs)} in the queue</Chip>
				)}
			</div>
		</div>
		<div className="flex items-center gap-2">
			{pinned && (
				<Button size="sm" variant="subtle" onClick={onClear}>
					<XIcon />
					Clear
				</Button>
			)}
			<Button size="sm" variant="outline" onClick={onShowStarts}>
				Show these starts
			</Button>
		</div>
	</div>
);
