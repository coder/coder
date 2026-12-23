import { cn } from "cn";
import { Alert } from "#/components/Alert/Alert";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { CopyButton } from "#/components/CopyButton/CopyButton";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
} from "#/components/Dialog/Dialog";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { OwnerDot, OwnerSplitBar } from "./StartupTimeParts";
import {
	OWNER_ORDER,
	OWNERS,
	STAGE_GROUPS,
	STAGES,
	START_TYPE_LABELS,
	type StageGroupId,
	type StageTiming,
	type WorkspaceStartTiming,
} from "./startupTimeModel";
import { formatDuration, ownerTotals, requestedAt } from "./startupTimeStats";

type StartTimelineDialogProps = {
	start: WorkspaceStartTiming | undefined;
	onClose: () => void;
	onFilterUser: (username: string) => void;
};

export const StartTimelineDialog: React.FC<StartTimelineDialogProps> = ({
	start,
	onClose,
	onFilterUser,
}) => (
	<Dialog
		open={start !== undefined}
		onOpenChange={(open) => !open && onClose()}
	>
		{start && (
			<DialogContent className="max-w-5xl gap-5">
				<StartTimeline
					start={start}
					onClose={onClose}
					onFilterUser={onFilterUser}
				/>
			</DialogContent>
		)}
	</Dialog>
);

const StartTimeline: React.FC<{
	start: WorkspaceStartTiming;
	onClose: () => void;
	onFilterUser: (username: string) => void;
}> = ({ start, onClose, onFilterUser }) => {
	const totals = ownerTotals(start);
	const scaleMs = Math.max(
		start.duration_ms,
		...start.stages.map((stage) => stage.start_offset_ms + stage.duration_ms),
	);
	const groups = STAGE_GROUPS.map((group) => ({
		group,
		stages: start.stages
			.filter((stage) => STAGES[stage.stage].group === group.id)
			.sort((a, b) => a.start_offset_ms - b.start_offset_ms),
	}))
		.filter((entry) => entry.stages.length > 0)
		.sort(
			(a, b) =>
				Number(a.group.id === "unmeasured") -
					Number(b.group.id === "unmeasured") ||
				firstOffset(a.stages) - firstOffset(b.stages) ||
				groupOrder(a.group.id) - groupOrder(b.group.id),
		);

	return (
		<>
			<DialogHeader>
				<DialogTitle className="flex flex-wrap items-center gap-2">
					{start.owner.username}/{start.workspace_name}
					<Badge
						size="sm"
						variant={
							start.start_type === "prebuild_claim" ? "green" : "default"
						}
					>
						{START_TYPE_LABELS[start.start_type]}
					</Badge>
					{start.prebuild_outcome === "missed" && (
						<Badge size="sm" variant="warning">
							Prebuild missed: pool was empty
						</Badge>
					)}
				</DialogTitle>
				<DialogDescription>
					Requested{" "}
					{new Date(requestedAt(start)).toLocaleString("en-US", {
						weekday: "short",
						month: "short",
						day: "numeric",
						hour: "numeric",
						minute: "2-digit",
					})}
					{start.initiator === "autostart"
						? " by its autostart schedule"
						: ` by ${start.owner.name}`}
					. Template version {start.template_version_name}, preset{" "}
					{start.preset_name}.
				</DialogDescription>
			</DialogHeader>

			{start.status === "failed" && start.error && (
				<Alert severity="error">{start.error}</Alert>
			)}

			<div className="grid grid-cols-2 gap-4 md:grid-cols-4">
				<Stat
					label={start.status === "ready" ? "Ready after" : "Failed after"}
					value={formatDuration(start.duration_ms)}
					tone={start.status === "failed" ? "destructive" : undefined}
				/>
				{OWNER_ORDER.map((owner) => (
					<Stat
						key={owner}
						label={OWNERS[owner].label}
						value={formatDuration(totals[owner])}
						owner={owner}
					/>
				))}
			</div>
			<OwnerSplitBar ownerMs={totals} />

			<div className="rounded-lg border border-surface-quaternary">
				<div className="flex items-center border-b border-surface-quaternary px-4 py-2 text-xs text-content-secondary">
					<div className="w-72 shrink-0">Stage</div>
					<div className="relative flex-1">
						<span>0s</span>
						<span className="absolute right-0">{formatDuration(scaleMs)}</span>
					</div>
					<div className="w-20 shrink-0 text-right">Took</div>
				</div>
				<div className="max-h-[45vh] overflow-y-auto px-4 py-2">
					{groups.map(({ group, stages }) => (
						<div key={group.id} className="py-1.5">
							<div className="text-xs font-semibold uppercase tracking-wide text-content-secondary">
								{group.label}
							</div>
							{stages.map((stage, index) => (
								<TimelineRow
									key={`${stage.stage}-${stage.name ?? index}-${stage.start_offset_ms}`}
									stage={stage}
									scaleMs={scaleMs}
									readyMs={
										start.status === "ready" ? start.duration_ms : undefined
									}
								/>
							))}
						</div>
					))}
				</div>
			</div>

			<DialogFooter className="flex-wrap gap-2">
				<CopyButton
					text={JSON.stringify(start, null, 2)}
					label="Copy this start as JSON"
				/>
				<Button
					variant="outline"
					onClick={() => {
						onFilterUser(start.owner.username);
						onClose();
					}}
				>
					Only show {start.owner.username}'s starts
				</Button>
				<Button onClick={onClose}>Close</Button>
			</DialogFooter>
		</>
	);
};

const groupOrder = (id: StageGroupId) =>
	STAGE_GROUPS.findIndex((group) => group.id === id);

const firstOffset = (stages: readonly StageTiming[]) =>
	Math.min(...stages.map((stage) => stage.start_offset_ms));

const TimelineRow: React.FC<{
	stage: StageTiming;
	scaleMs: number;
	readyMs: number | undefined;
}> = ({ stage, scaleMs, readyMs }) => {
	const definition = STAGES[stage.stage];
	const left = (stage.start_offset_ms / scaleMs) * 100;
	const width = Math.max(0.4, (stage.duration_ms / scaleMs) * 100);
	const background = stage.stage === "startup_script" && !stage.blocks_ready;
	return (
		<div className="flex items-center py-1 text-sm">
			<div className="flex w-72 shrink-0 items-center gap-2 pr-3">
				<OwnerDot owner={definition.owner} />
				<span
					className={cn(
						"truncate",
						stage.failed ? "text-content-destructive" : "text-content-primary",
					)}
				>
					{stage.name ?? definition.label}
				</span>
				{background && (
					<span className="shrink-0 text-xs text-content-secondary">
						background
					</span>
				)}
			</div>
			<div className="relative h-4 flex-1">
				{readyMs !== undefined && (
					<div
						className="absolute inset-y-[-6px] w-px bg-content-success"
						style={{ left: `${(readyMs / scaleMs) * 100}%` }}
					/>
				)}
				<Tooltip>
					<TooltipTrigger asChild>
						<div
							className={cn(
								"absolute inset-y-0 rounded-sm",
								stage.failed
									? "bg-content-destructive"
									: OWNERS[definition.owner].barClassName,
								background && "opacity-40",
							)}
							style={{ left: `${left}%`, width: `${width}%` }}
						/>
					</TooltipTrigger>
					<TooltipContent className="max-w-80">
						{definition.description}
					</TooltipContent>
				</Tooltip>
			</div>
			<div className="w-20 shrink-0 text-right tabular-nums text-content-secondary">
				{formatDuration(stage.duration_ms)}
			</div>
		</div>
	);
};

const Stat: React.FC<{
	label: string;
	value: string;
	owner?: keyof typeof OWNERS;
	tone?: "destructive";
}> = ({ label, value, owner, tone }) => (
	<div className="flex flex-col gap-0.5">
		<span className="flex items-center gap-1.5 text-xs text-content-secondary">
			{owner && <OwnerDot owner={owner} />}
			{label}
		</span>
		<span
			className={cn(
				"text-lg font-semibold tabular-nums",
				tone === "destructive"
					? "text-content-destructive"
					: "text-content-primary",
			)}
		>
			{value}
		</span>
	</div>
);
