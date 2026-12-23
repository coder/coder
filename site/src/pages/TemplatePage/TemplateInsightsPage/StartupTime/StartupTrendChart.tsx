import {
	Bar,
	BarChart,
	CartesianGrid,
	ReferenceLine,
	XAxis,
	YAxis,
} from "recharts";
import {
	type ChartConfig,
	ChartContainer,
	ChartTooltip,
} from "#/components/Chart/Chart";
import { Chip, GlanceCard, OwnerDot, SectionHeading } from "./StartupTimeParts";
import { OWNER_ORDER, OWNERS } from "./startupTimeModel";
import {
	formatDuration,
	type TimeRange,
	type TrendBucket,
} from "./startupTimeStats";

const chartConfig = {
	coder: { label: OWNERS.coder.label, color: OWNERS.coder.color },
	customer: { label: OWNERS.customer.label, color: OWNERS.customer.color },
	unknown: { label: OWNERS.unknown.label, color: OWNERS.unknown.color },
} satisfies ChartConfig;

const formatAxisDuration = (seconds: number) => {
	if (seconds < 60) {
		return `${Math.round(seconds)}s`;
	}
	const minutes = Math.floor(seconds / 60);
	const rest = Math.round(seconds % 60);
	return rest === 0 ? `${minutes}m` : `${minutes}m ${rest}s`;
};

const tickInterval: Record<TimeRange, number> = {
	"24h": 2,
	"7d": 0,
	"30d": 4,
};

type StartupTrendChartProps = {
	buckets: readonly TrendBucket[];
	range: TimeRange;
	includeFailed: boolean;
	onSelectVersion: (version: string) => void;
};

export const StartupTrendChart: React.FC<StartupTrendChartProps> = ({
	buckets,
	range,
	includeFailed,
	onSelectVersion,
}) => {
	const byStart = new Map(buckets.map((bucket) => [bucket.start, bucket]));
	const versionBuckets = buckets.filter((bucket) => bucket.versions.length);

	return (
		<GlanceCard className="h-full">
			<SectionHeading
				eyebrow="Over time"
				title="Startup time over time"
				description={`${includeFailed ? "Average time until ready, or until a failed start stopped," : "Average time to ready,"} split by who can make it faster. Dashed lines mark template version pushes.`}
				actions={
					<div className="flex flex-wrap items-center gap-3 text-xs text-content-secondary">
						{OWNER_ORDER.map((owner) => (
							<span key={owner} className="flex items-center gap-1.5">
								<OwnerDot owner={owner} />
								{OWNERS[owner].shortLabel}
							</span>
						))}
						{versionBuckets.flatMap((bucket) =>
							bucket.versions.map((version) => (
								<button
									key={version}
									type="button"
									onClick={() => onSelectVersion(version)}
									className="cursor-pointer border-none bg-transparent p-0"
								>
									<Chip className="border-dashed hover:text-content-primary">
										Show {version} starts
									</Chip>
								</button>
							)),
						)}
					</div>
				}
			/>
			<ChartContainer
				config={chartConfig}
				className="aspect-auto h-56 w-full font-mono"
			>
				<BarChart
					accessibilityLayer
					data={[...buckets]}
					margin={{ top: 20, right: 8, left: 0, bottom: 0 }}
					barCategoryGap={range === "30d" ? "28%" : "18%"}
				>
					<CartesianGrid
						vertical={false}
						strokeDasharray="2 4"
						stroke="hsl(var(--surface-quaternary))"
					/>
					<XAxis
						dataKey="start"
						tickLine={false}
						axisLine={false}
						tickMargin={8}
						interval={tickInterval[range]}
						tick={{ fontSize: 10 }}
						tickFormatter={(value: number) => byStart.get(value)?.tick ?? ""}
					/>
					<YAxis
						tickLine={false}
						axisLine={false}
						width={64}
						tick={{ fontSize: 10 }}
						tickFormatter={(value: number) =>
							value === 0 ? "" : formatAxisDuration(value)
						}
					/>
					<ChartTooltip
						cursor={{ fill: "hsl(var(--surface-tertiary))", opacity: 0.6 }}
						content={({ active, label }) => (
							<TrendTooltip
								active={active}
								bucket={byStart.get(Number(label))}
							/>
						)}
					/>
					{OWNER_ORDER.map((owner, index) => (
						<Bar
							key={owner}
							dataKey={owner}
							stackId="owner"
							fill={`var(--color-${owner})`}
							radius={index === OWNER_ORDER.length - 1 ? [2, 2, 0, 0] : 0}
							isAnimationActive={false}
						/>
					))}
					{versionBuckets.map((bucket) => (
						<ReferenceLine
							key={bucket.start}
							x={bucket.start}
							isFront
							stroke="hsl(var(--content-secondary))"
							strokeDasharray="3 3"
							label={{
								value: bucket.versions.join(", "),
								position: "top",
								fill: "hsl(var(--content-primary))",
								fontSize: 10,
							}}
						/>
					))}
				</BarChart>
			</ChartContainer>
		</GlanceCard>
	);
};

const TrendTooltip: React.FC<{
	active?: boolean;
	bucket: TrendBucket | undefined;
}> = ({ active, bucket }) => {
	if (!active || !bucket) {
		return null;
	}
	return (
		<div className="grid min-w-56 gap-1.5 rounded-lg border border-solid border-border bg-surface-primary px-3 py-2 font-sans text-xs shadow-xl">
			<div className="font-medium text-content-primary">{bucket.title}</div>
			{bucket.count === 0 ? (
				<div className="text-content-secondary">No starts</div>
			) : (
				<>
					<div className="text-content-secondary">
						{bucket.count.toLocaleString("en-US")}{" "}
						{bucket.count === 1 ? "start" : "starts"}. Typical{" "}
						{formatDuration(bucket.typicalMs)}, slow starts{" "}
						{formatDuration(bucket.slowMs)}
					</div>
					{OWNER_ORDER.map((owner) => (
						<div
							key={owner}
							className="flex items-center justify-between gap-4"
						>
							<span className="flex items-center gap-1.5 text-content-secondary">
								<OwnerDot owner={owner} />
								{OWNERS[owner].shortLabel}
							</span>
							<span className="font-mono tabular-nums text-content-primary">
								{formatDuration(bucket[owner] * 1000)}
							</span>
						</div>
					))}
				</>
			)}
			{bucket.versions.length > 0 && (
				<div className="text-content-primary">
					Pushed {bucket.versions.join(", ")}
				</div>
			)}
		</div>
	);
};
