import { cn } from "cn";
import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { TooltipMessage, TooltipTitle } from "#/components/Tooltip/Tooltip";
import { OwnerDot, OwnerSplitBar, SectionHeading } from "./StartupTimeParts";
import { OWNER_ORDER, OWNERS } from "./startupTimeModel";
import {
	describeChange,
	formatDuration,
	formatShare,
	type StartupSummary as Summary,
} from "./startupTimeStats";

type StartupSummaryProps = {
	summary: Summary;
	previous: Summary;
	previousLabel: string;
	includeFailed: boolean;
};

export const StartupSummaryCards: React.FC<StartupSummaryProps> = ({
	summary,
	previous,
	previousLabel,
	includeFailed,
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
		<div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
			<SummaryCard
				title="Typical startup"
				help={`Half of the workspace starts were ready faster than this, and half took longer. Ready means the agent connected and every startup script that blocks login finished. ${includeFailed ? "Failed starts count with the time they ran before they stopped." : "Failed starts are left out."}`}
				value={formatDuration(summary.typicalMs)}
				caption="Half of starts were ready faster"
				change={typicalChange}
			/>
			<SummaryCard
				title="Slow starts"
				help="1 in 10 starts took longer than this. Use it to see how bad a slow day feels, without one very slow start skewing the number."
				value={formatDuration(summary.slowMs)}
				caption="1 in 10 starts took longer"
				change={slowChange}
			/>
			<SummaryCard
				title="Workspace starts"
				help="Starts that someone waited on. Scheduled autostarts and prebuild pool builds are left out unless you include them."
				value={summary.total.toLocaleString("en-US")}
				caption={`${summary.typeCounts.restart.toLocaleString("en-US")} restarts, ${summary.typeCounts.new.toLocaleString("en-US")} new, ${summary.typeCounts.prebuild_claim.toLocaleString("en-US")} prebuild claims`}
			/>
			<SummaryCard
				title="Failed starts"
				help="Starts that never became ready, grouped by the stage where they stopped. Turn on Include failed starts to count the time they ran in the startup times. They are off by default because a start that times out makes startup look slower than it is."
				value={`${summary.failed.toLocaleString("en-US")} (${formatShare(failedShare)})`}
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
				tone={summary.failed > 0 ? "warning" : undefined}
			/>
		</div>
	);
};

type SummaryCardProps = {
	title: string;
	help: string;
	value: string;
	caption: string;
	note?: string;
	change?: ReturnType<typeof describeChange>;
	tone?: "warning";
};

const SummaryCard: React.FC<SummaryCardProps> = ({
	title,
	help,
	value,
	caption,
	note,
	change,
	tone,
}) => (
	<div className="flex flex-col gap-1 rounded-lg border border-surface-quaternary bg-surface-primary p-4">
		<div className="flex items-center gap-1.5 text-xs font-medium text-content-secondary">
			{title}
			<InfoTooltip size="small">
				<TooltipTitle>{title}</TooltipTitle>
				<TooltipMessage>{help}</TooltipMessage>
			</InfoTooltip>
		</div>
		<div
			className={cn(
				"text-2xl font-semibold tabular-nums",
				tone === "warning" ? "text-content-warning" : "text-content-primary",
			)}
		>
			{value}
		</div>
		<div className="text-xs text-content-secondary">{caption}</div>
		{note && (
			<div className="text-xs font-medium text-content-secondary">{note}</div>
		)}
		{change && (
			<div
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
			</div>
		)}
	</div>
);

type OwnerSplitProps = {
	summary: Summary;
};

export const OwnerSplit: React.FC<OwnerSplitProps> = ({ summary }) => {
	const total = OWNER_ORDER.reduce(
		(sum, owner) => sum + summary.ownerAverageMs[owner],
		0,
	);
	return (
		<section>
			<SectionHeading
				title="Who can make it faster"
				description={`An average start took ${formatDuration(summary.averageMs)}. Here is how that time splits between Coder and your template.`}
			/>
			<OwnerSplitBar ownerMs={summary.ownerAverageMs} />
			<div className="mt-3 grid grid-cols-1 gap-3 md:grid-cols-3">
				{OWNER_ORDER.map((owner) => (
					<div key={owner} className="flex items-start gap-2">
						<OwnerDot owner={owner} className="mt-1.5" />
						<div className="min-w-0">
							<div className="text-sm font-medium text-content-primary">
								{OWNERS[owner].label}
								<span className="ml-2 tabular-nums text-content-secondary">
									{formatDuration(summary.ownerAverageMs[owner])} (
									{formatShare(
										total > 0 ? summary.ownerAverageMs[owner] / total : 0,
									)}
									)
								</span>
							</div>
							<p className="m-0 text-xs text-content-secondary">
								{OWNERS[owner].description}
							</p>
						</div>
					</div>
				))}
			</div>
		</section>
	);
};
