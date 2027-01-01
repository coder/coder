import { cn } from "cn";
import {
	AlarmClockIcon,
	CircleXIcon,
	MapPinIcon,
	PlusIcon,
	RotateCwIcon,
	ZapIcon,
} from "lucide-react";
import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { TooltipMessage, TooltipTitle } from "#/components/Tooltip/Tooltip";
import {
	GlanceCard,
	OwnerDot,
	OwnerSplitBar,
	SectionHeading,
} from "./StartupTimeParts";
import {
	OWNER_ORDER,
	OWNERS,
	START_TYPE_LABELS,
	type StartType,
} from "./startupTimeModel";
import {
	describeChange,
	formatDuration,
	formatShare,
	type HeatmapMetric,
	type PresetRow,
	type StartTypeRow,
	type StartupSummary as Summary,
	type TilePoint,
} from "./startupTimeStats";

type StartupSummaryProps = {
	summary: Summary;
	previous: Summary;
	previousLabel: string;
	includeFailed: boolean;
	series: readonly TilePoint[];
	metric: HeatmapMetric;
	onMetricChange: (metric: HeatmapMetric) => void;
};

/** Big numbers first. Each tile also picks what the heatmap shows. */
export const StartupSummaryCards: React.FC<StartupSummaryProps> = ({
	summary,
	previous,
	previousLabel,
	includeFailed,
	series,
	metric,
	onMetricChange,
}) => {
	const typicalChange = describeChange(
		summary.typicalMs,
		previous.typicalMs,
		previousLabel,
	);
	const slowChange = describeChange(
		summary.slowMs,
		previous.slowMs,
		previousLabel,
	);
	const failedShare = summary.total > 0 ? summary.failed / summary.total : 0;
	const topFailure = summary.failuresByGroup[0];

	return (
		<div className="grid grid-cols-2 gap-3">
			<StatTile
				metric="typical"
				selected={metric === "typical"}
				onSelect={onMetricChange}
				series={series}
				title="Typical startup"
				help={`Half of the workspace starts were ready faster than this, and half took longer. Ready means the agent connected and every startup script that blocks login finished. ${includeFailed ? "Failed starts count with the time they ran before they stopped." : "Failed starts are left out."}`}
				value={formatDuration(summary.typicalMs)}
				caption="Half of starts were ready faster"
				change={typicalChange}
			/>
			<StatTile
				metric="slow"
				selected={metric === "slow"}
				onSelect={onMetricChange}
				series={series}
				title="Slow starts"
				help="1 in 10 starts took longer than this. Use it to see how bad a slow day feels, without one very slow start skewing the number."
				value={formatDuration(summary.slowMs)}
				caption="1 in 10 starts took longer"
				change={slowChange}
			/>
			<StatTile
				metric="starts"
				selected={metric === "starts"}
				onSelect={onMetricChange}
				series={series}
				title="Workspace starts"
				help="Starts that someone waited on. Scheduled autostarts and prebuild pool builds are left out unless you include them."
				value={summary.total.toLocaleString("en-US")}
				caption={`${summary.typeCounts.restart.toLocaleString("en-US")} restarts, ${summary.typeCounts.new.toLocaleString("en-US")} new, ${summary.typeCounts.prebuild_claim.toLocaleString("en-US")} prebuild claims`}
			/>
			<StatTile
				metric="failed"
				selected={metric === "failed"}
				onSelect={onMetricChange}
				series={series}
				title="Failed starts"
				help="Starts that never became ready, grouped by the stage where they stopped. Turn on Include failed starts to count the time they ran in the startup times. They are off by default because a start that times out makes startup look slower than it is."
				value={summary.failed.toLocaleString("en-US")}
				suffix={formatShare(failedShare)}
				caption={
					topFailure
						? `Most stopped during ${topFailure.group.label.toLowerCase()}`
						: "No failures in this period"
				}
				note={
					summary.failed > 0
						? includeFailed
							? "Counted in startup times"
							: "Not counted in startup times"
						: undefined
				}
				tone={summary.failed > 0 ? "error" : undefined}
			/>
		</div>
	);
};

type StatTileProps = {
	metric: HeatmapMetric;
	selected: boolean;
	onSelect: (metric: HeatmapMetric) => void;
	series: readonly TilePoint[];
	title: string;
	help: string;
	value: string;
	suffix?: string;
	caption: string;
	note?: string;
	change?: ReturnType<typeof describeChange>;
	tone?: "error";
};

const StatTile: React.FC<StatTileProps> = ({
	metric,
	selected,
	onSelect,
	series,
	title,
	help,
	value,
	suffix,
	caption,
	note,
	change,
	tone,
}) => (
	<div className="relative">
		<button
			type="button"
			aria-pressed={selected}
			onClick={() => onSelect(metric)}
			className={cn(
				"flex h-full w-full cursor-pointer flex-col gap-1.5 rounded-lg border border-solid p-4 pr-10 text-left transition-colors",
				tone === "error" ? "bg-surface-red/30" : "bg-surface-secondary",
				selected
					? "border-content-secondary"
					: tone === "error"
						? "border-border-destructive/30 hover:border-border-destructive/60"
						: "border-border hover:border-border-secondary",
			)}
		>
			<span className="text-xs font-medium text-content-secondary">
				{title}
			</span>
			<span
				className={cn(
					"font-mono text-3xl font-normal leading-tight tracking-tight tabular-nums",
					tone === "error"
						? "text-content-destructive"
						: "text-content-primary",
				)}
			>
				{value}
				{suffix && (
					<>
						{" "}
						<span className="ml-1 text-base text-content-secondary">
							({suffix})
						</span>
					</>
				)}
			</span>
			<span className="text-xs text-content-secondary">{caption}</span>
			{note && (
				<span className="text-xs font-medium text-content-secondary">
					{note}
				</span>
			)}
			{change && (
				<span
					className={cn(
						"text-xs font-medium",
						change.direction === "slower" && "text-content-warning",
						change.direction === "faster" && "text-content-success",
						change.direction === "same" && "text-content-secondary",
					)}
				>
					{change.direction === "slower"
						? "▲ "
						: change.direction === "faster"
							? "▼ "
							: ""}
					{change.text}
				</span>
			)}
			<MiniBars
				points={series}
				metric={metric}
				tone={tone}
				selected={selected}
			/>
			<span
				className={cn(
					"flex items-center gap-1.5 font-mono text-2xs uppercase tracking-[0.12em]",
					selected ? "text-content-primary" : "text-content-secondary",
				)}
			>
				<span
					aria-hidden
					className={cn(
						"size-1.5 rounded-full",
						selected
							? "bg-content-primary"
							: "border border-solid border-content-secondary",
					)}
				/>
				{selected ? "On the heatmap" : "Show on the heatmap"}
			</span>
		</button>
		<div className="absolute right-3 top-3.5">
			<InfoTooltip size="small">
				<TooltipTitle>{title}</TooltipTitle>
				<TooltipMessage>{help}</TooltipMessage>
			</InfoTooltip>
		</div>
	</div>
);

const MiniBars: React.FC<{
	points: readonly TilePoint[];
	metric: HeatmapMetric;
	tone?: "error";
	selected: boolean;
}> = ({ points, metric, tone, selected }) => {
	const max = Math.max(0, ...points.map((point) => point[metric]));
	return (
		<span aria-hidden className="mt-auto flex h-7 items-end gap-px pt-2">
			{points.map((point) => {
				const value = point[metric];
				return (
					<span
						key={point.at}
						className={cn(
							"flex-1 rounded-[1px]",
							value === 0
								? "bg-surface-tertiary"
								: tone === "error"
									? "bg-highlight-red/70"
									: selected
										? "bg-content-primary/70"
										: "bg-content-secondary/40",
						)}
						style={{
							height:
								max > 0 && value > 0
									? `${Math.max(10, (value / max) * 100)}%`
									: "2px",
						}}
					/>
				);
			})}
		</span>
	);
};

type OwnerSplitProps = {
	summary: Summary;
};

export const OwnerSplit: React.FC<OwnerSplitProps> = ({ summary }) => {
	const total = OWNER_ORDER.reduce(
		(sum, owner) => sum + summary.ownerAverageMs[owner],
		0,
	);
	return (
		<GlanceCard className="h-full">
			<SectionHeading
				eyebrow="Who can fix it"
				title="Who can make it faster"
				description={`An average start took ${formatDuration(summary.averageMs)}. Here is how that time splits between Coder and your template.`}
			/>
			<OwnerSplitBar ownerMs={summary.ownerAverageMs} />
			<div className="mt-3 flex flex-col">
				{OWNER_ORDER.map((owner, index) => (
					<div
						key={owner}
						className={cn(
							"flex items-start justify-between gap-4 py-3",
							index > 0 && "border-0 border-t border-solid border-border",
						)}
					>
						<div className="flex min-w-0 items-start gap-2.5">
							<OwnerDot owner={owner} className="mt-1.5" />
							<div className="min-w-0">
								<div className="text-sm text-content-primary">
									{OWNERS[owner].label}
								</div>
								<p className="m-0 mt-0.5 text-xs text-content-secondary">
									{OWNERS[owner].description}
								</p>
							</div>
						</div>
						<div className="shrink-0 text-right">
							<div className="font-mono text-sm text-content-primary">
								{formatDuration(summary.ownerAverageMs[owner])}
							</div>
							<div className="font-mono text-2xs text-content-secondary">
								{formatShare(
									total > 0 ? summary.ownerAverageMs[owner] / total : 0,
								)}
							</div>
						</div>
					</div>
				))}
			</div>
		</GlanceCard>
	);
};

const startTypeIcons: Record<StartType, React.ReactNode> = {
	restart: <RotateCwIcon />,
	new: <PlusIcon />,
	prebuild_claim: <ZapIcon />,
};

type StartTypeListProps = {
	rows: readonly StartTypeRow[];
	presets: readonly PresetRow[];
	failed: number;
	excludedAutostarts: number;
	includeAutostarts: boolean;
	activeFilters: readonly string[];
	onFilter: (token: string) => void;
	onIncludeAutostarts: () => void;
};

/** Inbox-style rows with counts on the right. Each row filters the panel. */
export const StartTypeList: React.FC<StartTypeListProps> = ({
	rows,
	presets,
	failed,
	excludedAutostarts,
	includeAutostarts,
	activeFilters,
	onFilter,
	onIncludeAutostarts,
}) => (
	<GlanceCard className="flex h-full flex-col">
		<SectionHeading
			eyebrow="Starts"
			title="What kind of starts"
			description="Select a row to filter everything below."
		/>
		<ul className="m-0 -mx-2 flex list-none flex-col gap-0.5 p-0">
			{rows.map((row) => (
				<InboxRow
					key={row.type}
					icon={startTypeIcons[row.type]}
					label={START_TYPE_LABELS[row.type]}
					detail={
						row.count > 0 ? `${formatDuration(row.typicalMs)} typical` : ""
					}
					count={row.count}
					active={activeFilters.includes(`type:${row.type}`)}
					onClick={() => onFilter(`type:${row.type}`)}
				/>
			))}
			<InboxRow
				icon={<CircleXIcon />}
				label="Failed"
				detail="Never became ready"
				count={failed}
				tone={failed > 0 ? "error" : undefined}
				active={activeFilters.includes("status:failed")}
				onClick={() => onFilter("status:failed")}
			/>
			{!includeAutostarts && excludedAutostarts > 0 && (
				<InboxRow
					icon={<AlarmClockIcon />}
					label="Autostarts"
					detail="Left out, nobody waits on them"
					count={excludedAutostarts}
					muted
					onClick={onIncludeAutostarts}
				/>
			)}
		</ul>
		{presets.length > 1 && (
			<>
				<div className="mb-1 mt-4 font-mono text-2xs uppercase tracking-[0.12em] text-content-secondary">
					By preset
				</div>
				<ul className="m-0 -mx-2 flex list-none flex-col gap-0.5 p-0">
					{presets.map((row) => (
						<InboxRow
							key={row.preset}
							icon={<MapPinIcon />}
							label={row.preset}
							detail={`${formatDuration(row.typicalMs)} typical`}
							count={row.count}
							active={activeFilters.includes(`preset:${row.preset}`)}
							onClick={() => onFilter(`preset:${row.preset}`)}
						/>
					))}
				</ul>
			</>
		)}
	</GlanceCard>
);

const InboxRow: React.FC<{
	icon: React.ReactNode;
	label: string;
	detail: string;
	count: number;
	active?: boolean;
	muted?: boolean;
	tone?: "error";
	onClick: () => void;
}> = ({ icon, label, detail, count, active, muted, tone, onClick }) => (
	<li>
		<button
			type="button"
			aria-pressed={active}
			onClick={onClick}
			className={cn(
				"flex w-full cursor-pointer items-center gap-3 rounded-md border-none px-2 py-2 text-left",
				active
					? "bg-surface-tertiary"
					: "bg-transparent hover:bg-surface-tertiary",
			)}
		>
			<span
				className={cn(
					"flex shrink-0 [&_svg]:size-icon-sm",
					tone === "error"
						? "text-content-destructive"
						: "text-content-secondary",
				)}
			>
				{icon}
			</span>
			<span
				className={cn(
					"min-w-0 flex-1 truncate text-sm",
					muted ? "text-content-secondary" : "text-content-primary",
				)}
			>
				{label}
			</span>
			<span className="hidden truncate font-mono text-2xs text-content-secondary sm:inline">
				{detail}
			</span>
			<span
				className={cn(
					"min-w-8 rounded-sm px-1.5 text-right font-mono text-sm tabular-nums",
					tone === "error"
						? "bg-surface-red text-content-destructive"
						: muted
							? "text-content-secondary"
							: "text-content-primary",
				)}
			>
				{count.toLocaleString("en-US")}
			</span>
		</button>
	</li>
);
