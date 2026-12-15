import { cn } from "cn";
import { ArrowUpRightIcon } from "lucide-react";
import { useId } from "react";
import { Link } from "react-router";
import type { ChatCost } from "#/api/typesGenerated";
import { NewTabLabel } from "#/components/Link/Link";
import { formatCostMicros } from "#/utils/currency";
import type { DisplayWorkspaceStatusType } from "#/utils/workspace";
import type { OverviewWorkspaceStatus } from "../utils/overviewWorkspace";
import { StatusIcon } from "./StatusIcon";

/** Chat tree cost. "unavailable" when the cost request failed. */
export type OverviewCost =
	| Pick<ChatCost, "total_cost_micros" | "unpriced_request_count">
	| "unavailable";

/** The chat's workspace. "unavailable" when it could not be loaded. */
export type OverviewWorkspace =
	| {
			name: string;
			/** The workspace page. */
			href: string;
			status: OverviewWorkspaceStatus;
	  }
	| "unavailable";

type ChatOverviewCardSummaryProps = {
	cost: OverviewCost | undefined;
	/** The cost covers the parent chat and its other subagents too. */
	isSubagent: boolean;
	workspace: OverviewWorkspace | undefined;
};

/**
 * The card's top area: the chat's cost beside its workspace. Either cell
 * takes the full width alone. With both, the cost keeps its usual width when
 * its text and the workspace name fit, and never shrinks past that text.
 */
export const ChatOverviewCardSummary: React.FC<
	ChatOverviewCardSummaryProps
> = ({ cost, isSubagent, workspace }) => {
	if (!cost && !workspace) {
		return null;
	}
	return (
		<div className="flex divide-x divide-solid divide-border">
			{cost && (
				<div
					// flex-shrink: 1 would truncate the name while spare cost width remains.
					className={cn(
						"flex flex-col items-start px-3 pt-2 pb-3 text-content-primary",
						workspace
							? "box-content w-18 min-w-min shrink-[100000]"
							: "min-w-0 flex-1",
					)}
				>
					<CellLabel>Cost</CellLabel>
					{cost === "unavailable" ? (
						<CellValue className="whitespace-nowrap text-content-secondary">
							Unavailable
						</CellValue>
					) : (
						<CellValue className="whitespace-nowrap tabular-nums">
							{formatCostMicros(cost.total_cost_micros)}
						</CellValue>
					)}
					{getCostNotes(cost, isSubagent).map((note) => (
						<span key={note} className="mt-0.5 text-xs text-content-secondary">
							{note}
						</span>
					))}
				</div>
			)}
			{workspace && <WorkspaceCell workspace={workspace} />}
		</div>
	);
};

const getCostNotes = (cost: OverviewCost, isSubagent: boolean): string[] => {
	if (cost === "unavailable") {
		return [];
	}
	const notes: string[] = [];
	if (isSubagent) {
		notes.push("Whole chat total");
	}
	const unpriced = cost.unpriced_request_count;
	if (unpriced > 0) {
		notes.push(
			`Excludes unpriced usage from ${unpriced} request${unpriced === 1 ? "" : "s"}`,
		);
	}
	return notes;
};

type CellLabelProps = React.PropsWithChildren<{ id?: string }>;

const CellLabel: React.FC<CellLabelProps> = ({ id, children }) => (
	<span
		id={id}
		className="text-xs font-medium leading-6 text-content-secondary"
	>
		{children}
	</span>
);

type CellValueProps = React.PropsWithChildren<{ className?: string }>;

const CellValue: React.FC<CellValueProps> = ({ className, children }) => (
	<span className={cn("text-[13px] font-normal leading-4.5", className)}>
		{children}
	</span>
);

const workspaceStatusDisplay: Record<
	OverviewWorkspaceStatus["kind"],
	{ icon: DisplayWorkspaceStatusType; className: string }
> = {
	issue: { icon: "error", className: "text-content-destructive" },
	stopping_soon: { icon: "success", className: "text-content-warning" },
	in_progress: { icon: "active", className: "text-content-secondary" },
	running: { icon: "success", className: "text-content-success" },
	stopped: { icon: "inactive", className: "text-content-destructive" },
};

type WorkspaceCellProps = { workspace: OverviewWorkspace };

const WorkspaceCell: React.FC<WorkspaceCellProps> = ({ workspace }) => {
	const labelId = useId();
	return (
		<section
			aria-labelledby={labelId}
			// The right padding keeps the link at least 12px from the middle of
			// the card's scrollbar, as the sections keep their controls.
			className="flex min-w-0 flex-auto flex-col py-2 pl-3 pr-4"
		>
			<CellLabel id={labelId}>Workspace</CellLabel>
			{workspace === "unavailable" ? (
				<CellValue className="text-content-secondary">Unavailable</CellValue>
			) : (
				<div className="flex gap-2">
					<StatusIcon
						type={workspaceStatusDisplay[workspace.status.kind].icon}
						className="mt-px size-4 shrink-0 text-content-secondary"
					/>
					<div className="flex min-w-0 flex-col">
						<Link
							to={workspace.href}
							target="_blank"
							rel="noreferrer"
							className={cn(
								"flex items-start gap-1 rounded-sm text-content-primary no-underline hover:underline",
								"focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
							)}
						>
							<CellValue className="min-w-0 truncate">
								{workspace.name}
							</CellValue>
							<ArrowUpRightIcon
								aria-hidden
								className="mt-0.5 size-3.5 shrink-0 text-content-secondary"
							/>
							<NewTabLabel />
						</Link>
						<span
							className={cn(
								"mt-0.5 text-xs",
								workspaceStatusDisplay[workspace.status.kind].className,
							)}
						>
							{workspace.status.label}
						</span>
					</div>
				</div>
			)}
		</section>
	);
};
