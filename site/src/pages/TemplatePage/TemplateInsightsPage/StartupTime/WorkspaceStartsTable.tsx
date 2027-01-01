import { cn } from "cn";
import { CircleCheckIcon, CircleXIcon, XIcon } from "lucide-react";
import { useState } from "react";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { Chip, OwnerSplitBar, SectionHeading } from "./StartupTimeParts";
import {
	STAGE_GROUPS,
	STAGES,
	START_TYPE_LABELS,
	type WorkspaceStartTiming,
} from "./startupTimeModel";
import { formatDuration, ownerTotals, requestedAt } from "./startupTimeStats";

type SortMode = "slowest" | "recent" | "failed";

const SORT_LABELS: Record<SortMode, string> = {
	slowest: "Slowest first",
	recent: "Most recent",
	failed: "Failed only",
};

const SORT_MODES: readonly SortMode[] = ["slowest", "recent", "failed"];

const PAGE_SIZE = 10;

type WorkspaceStartsTableProps = {
	id: string;
	starts: readonly WorkspaceStartTiming[];
	onSelect: (start: WorkspaceStartTiming) => void;
	/** Set when the heatmap narrowed the list to one hour of the week. */
	scopeLabel?: string;
	onClearScope?: () => void;
};

export const WorkspaceStartsTable: React.FC<WorkspaceStartsTableProps> = ({
	id,
	starts,
	onSelect,
	scopeLabel,
	onClearScope,
}) => {
	const [sort, setSort] = useState<SortMode>("slowest");
	const [visible, setVisible] = useState(PAGE_SIZE);

	const sorted =
		sort === "failed"
			? starts
					.filter((start) => start.status === "failed")
					.sort((a, b) => requestedAt(b) - requestedAt(a))
			: [...starts].sort((a, b) =>
					sort === "slowest"
						? b.duration_ms - a.duration_ms
						: requestedAt(b) - requestedAt(a),
				);
	const shown = sorted.slice(0, visible);

	return (
		<section id={id} className="scroll-mt-24">
			<SectionHeading
				eyebrow="Starts"
				title="Individual starts"
				description={
					<span className="inline-flex flex-wrap items-center gap-2">
						Every start in the current filter. Select one to see its full
						timeline.
						{scopeLabel && (
							<button
								type="button"
								onClick={onClearScope}
								aria-label={`Stop showing only ${scopeLabel}`}
								className="cursor-pointer border-none bg-transparent p-0"
							>
								<Chip className="gap-1 text-content-primary">
									Only {scopeLabel}
									<XIcon className="size-3" />
								</Chip>
							</button>
						)}
					</span>
				}
				actions={
					<fieldset
						aria-label="Sort starts"
						className="m-0 flex gap-1 border-none p-0"
					>
						{SORT_MODES.map((mode) => (
							<Button
								key={mode}
								size="sm"
								variant={sort === mode ? "default" : "outline"}
								aria-pressed={sort === mode}
								onClick={() => {
									setSort(mode);
									setVisible(PAGE_SIZE);
								}}
							>
								{SORT_LABELS[mode]}
							</Button>
						))}
					</fieldset>
				}
			/>
			<div className="overflow-hidden rounded-lg border border-solid border-border bg-surface-secondary">
				<Table aria-label="Individual workspace starts" className="text-sm">
					<TableHeader>
						<TableRow>
							<TableHead>Requested</TableHead>
							<TableHead>Person</TableHead>
							<TableHead>Workspace</TableHead>
							<TableHead>Type</TableHead>
							<TableHead>Version</TableHead>
							<TableHead className="text-right">Startup time</TableHead>
							<TableHead className="w-48">Where the time went</TableHead>
							<TableHead>Result</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{shown.length === 0 ? (
							<TableRow>
								<TableCell colSpan={8} className="py-8 text-center">
									{sort === "failed"
										? "No failed starts match these filters."
										: "No starts match these filters."}
								</TableCell>
							</TableRow>
						) : (
							shown.map((start) => (
								<StartRow
									key={start.build_id}
									start={start}
									onSelect={onSelect}
								/>
							))
						)}
					</TableBody>
				</Table>
			</div>
			{sorted.length > visible && (
				<div className="mt-3 flex items-center justify-center gap-3 text-xs text-content-secondary">
					Showing {shown.length} of {sorted.length.toLocaleString("en-US")}
					<Button
						size="sm"
						variant="outline"
						onClick={() => setVisible((count) => count + PAGE_SIZE)}
					>
						Show {Math.min(PAGE_SIZE, sorted.length - visible)} more
					</Button>
				</div>
			)}
		</section>
	);
};

const StartRow: React.FC<{
	start: WorkspaceStartTiming;
	onSelect: (start: WorkspaceStartTiming) => void;
}> = ({ start, onSelect }) => {
	const failedGroupId = start.failed_stage
		? STAGES[start.failed_stage].group
		: undefined;
	const failedGroup = STAGE_GROUPS.find((group) => group.id === failedGroupId);
	return (
		<TableRow
			className="cursor-pointer hover:bg-surface-tertiary"
			onClick={() => onSelect(start)}
		>
			<TableCell className="whitespace-nowrap">
				{new Date(requestedAt(start)).toLocaleString("en-US", {
					month: "short",
					day: "numeric",
					hour: "numeric",
					minute: "2-digit",
				})}
				{start.initiator === "autostart" && (
					<span className="ml-1 text-xs text-content-secondary">
						(autostart)
					</span>
				)}
			</TableCell>
			<TableCell>
				<div className="flex items-center gap-2 text-content-primary">
					<Avatar size="sm" fallback={start.owner.username} />
					{start.owner.username}
				</div>
			</TableCell>
			<TableCell>
				<button
					type="button"
					className="cursor-pointer border-none bg-transparent p-0 font-medium text-content-link hover:underline"
					onClick={(event) => {
						event.stopPropagation();
						onSelect(start);
					}}
				>
					{start.workspace_name}
				</button>
			</TableCell>
			<TableCell>
				<div className="flex flex-wrap gap-1">
					<Badge
						size="sm"
						variant={
							start.start_type === "prebuild_claim" ? "green" : "default"
						}
						className="whitespace-nowrap px-1.5"
					>
						{START_TYPE_LABELS[start.start_type]}
					</Badge>
					{start.prebuild_outcome === "missed" && (
						<Badge
							size="sm"
							variant="warning"
							className="whitespace-nowrap px-1.5"
						>
							Prebuild missed
						</Badge>
					)}
				</div>
			</TableCell>
			<TableCell className="whitespace-nowrap">
				{start.template_version_name}
				<span className="ml-1 text-xs text-content-secondary">
					{start.preset_name}
				</span>
			</TableCell>
			<TableCell
				className={cn(
					"whitespace-nowrap text-right font-mono tabular-nums",
					start.status === "failed"
						? "text-content-destructive"
						: "text-content-primary",
				)}
			>
				{formatDuration(start.duration_ms)}
			</TableCell>
			<TableCell>
				<OwnerSplitBar ownerMs={ownerTotals(start)} size="sm" />
			</TableCell>
			<TableCell className="whitespace-nowrap">
				{start.status === "ready" ? (
					<span className="inline-flex items-center gap-1.5">
						<CircleCheckIcon className="size-icon-xs text-content-success" />
						Ready
					</span>
				) : (
					<span className="inline-flex items-center gap-1.5 text-content-destructive">
						<CircleXIcon className="size-icon-xs" />
						Failed in {failedGroup?.label.toLowerCase() ?? "an unknown stage"}
					</span>
				)}
			</TableCell>
		</TableRow>
	);
};
