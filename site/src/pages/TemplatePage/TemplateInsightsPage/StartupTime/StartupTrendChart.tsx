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
import { OwnerDot, SectionHeading } from "./StartupTimeParts";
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
		<section>
			<SectionHeading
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
									className="cursor-pointer rounded border border-dashed border-border-warning bg-transparent px-1.5 py-0.5 text-xs text-content-warning hover:bg-surface-orange"
								>
									Show {version} starts
								</button>
							)),
						)}
					</div>
				}
			/>
			<ChartContainer config={chartConfig} className="aspect-auto h-56 w-full">
				<BarChart
					accessibilityLayer
					data={[...buckets]}
					margin={{ top: 20, right: 8, left: 0, bottom: 0 }}
					barCategoryGap={range === "30d" ? "20%" : "12%"}
				>
					<CartesianGrid vertical={false} />
					<XAxis
						dataKey="start"
						tickLine={false}
						axisLine={false}
						tickMargin={8}
						interval={tickInterval[range]}
						tickFormatter={(value: number) => byStart.get(value)?.tick ?? ""}
					/>
					<YAxis
						tickLine={false}
						axisLine={false}
						width={72}
						tickFormatter={(value: number) =>
							value === 0 ? "" : formatAxisDuration(value)
						}
					/>
					<ChartTooltip
						cursor={{ fill: "hsl(var(--surface-quaternary))", opacity: 0.5 }}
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
							radius={index === OWNER_ORDER.length - 1 ? [3, 3, 0, 0] : 0}
							isAnimationActive={false}
						/>
					))}
					{versionBuckets.map((bucket) => (
						<ReferenceLine
							key={bucket.start}
							x={bucket.start}
							isFront
							stroke="hsl(var(--content-warning))"
							strokeDasharray="4 3"
							label={{
								value: bucket.versions.join(", "),
								position: "top",
								fill: "hsl(var(--content-warning))",
								fontSize: 11,
							}}
						/>
					))}
				</BarChart>
			</ChartContainer>
		</section>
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
		<div className="grid min-w-56 gap-1.5 rounded-lg border border-border bg-surface-primary px-3 py-2 text-xs shadow-xl">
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
							<span className="tabular-nums text-content-primary">
								{formatDuration(bucket[owner] * 1000)}
							</span>
						</div>
					))}
				</>
			)}
			{bucket.versions.length > 0 && (
				<div className="text-content-warning">
					Pushed {bucket.versions.join(", ")}
				</div>
			)}
		</div>
	);
};
