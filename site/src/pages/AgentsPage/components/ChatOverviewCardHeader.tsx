import { cn } from "cn";
import { ArrowUpRightIcon } from "lucide-react";
import { Link as RouterLink } from "react-router";
import type { ChatCost } from "#/api/typesGenerated";
import { NewTabLabel } from "#/components/Link/Link";
import { formatCostMicros } from "#/utils/currency";
import type { DisplayWorkspaceStatusType } from "#/utils/workspace";
import type { OverviewWorkspaceStatus } from "../utils/overviewWorkspaceStatus";
import { StatusIcon } from "./StatusIcon";

/** "unavailable" when the cost request failed. */
export type OverviewCost =
	| Pick<ChatCost, "total_cost_micros" | "unpriced_request_count">
	| "unavailable";

/** "unavailable" when the workspace request failed. */
export type OverviewWorkspace =
	| {
			name: string;
			href: string;
			status: OverviewWorkspaceStatus;
	  }
	| "unavailable";

type ChatOverviewCardHeaderProps = {
	cost: OverviewCost | undefined;
	/** The cost covers the parent chat and its other subagents too. */
	isSubagent: boolean;
	workspace: OverviewWorkspace | undefined;
	onOpenCost: () => void;
};

/**
 * Cost on the left and the chat's workspace on the right. A cell without
 * data is left out and the other one takes the full width.
 */
export const ChatOverviewCardHeader: React.FC<ChatOverviewCardHeaderProps> = ({
	cost,
	isSubagent,
	workspace,
	onOpenCost,
}) => {
	if (!cost && !workspace) {
		return null;
	}
	return (
		<div className="flex divide-x divide-solid divide-border">
			{cost && (
				<button
					type="button"
					onClick={onOpenCost}
					className={cn(
						"flex min-w-0 flex-col gap-1 px-4 py-3 text-left text-sm",
						"cursor-pointer hover:bg-surface-tertiary",
						"focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-content-link",
						workspace ? "shrink-0 basis-2/5" : "flex-1",
					)}
				>
					<span className="text-content-secondary">Cost</span>
					{cost === "unavailable" ? (
						<span className="text-content-secondary">Unavailable</span>
					) : (
						<span className="tabular-nums text-content-primary">
							{formatCostMicros(cost.total_cost_micros)}
						</span>
					)}
					{getCostNotes(cost, isSubagent).map((note) => (
						<span
							key={note}
							className="text-balance text-xs text-content-secondary"
						>
							{note}
						</span>
					))}
				</button>
			)}
			{workspace && (
				<div className="flex min-w-0 flex-1 flex-col gap-1 px-4 py-3">
					<span className="text-content-secondary">Workspace</span>
					{workspace === "unavailable" ? (
						<span className="text-content-secondary">Unavailable</span>
					) : (
						<>
							<RouterLink
								to={workspace.href}
								target="_blank"
								rel="noreferrer"
								className={cn(
									"flex items-center gap-2 rounded-sm text-content-primary no-underline hover:underline",
									"focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
								)}
							>
								<StatusIcon
									type={workspaceStatusIcon[workspace.status.kind]}
									className="size-4 shrink-0 text-content-secondary"
								/>
								<span className="truncate">{workspace.name}</span>
								<ArrowUpRightIcon
									aria-hidden
									className="size-3.5 shrink-0 text-content-secondary"
								/>
								<NewTabLabel />
							</RouterLink>
							<span
								className={cn(
									"pl-6",
									workspaceStatusClassName[workspace.status.kind],
								)}
							>
								{workspace.status.label}
							</span>
						</>
					)}
				</div>
			)}
		</div>
	);
};

type WorkspaceStatusKind = OverviewWorkspaceStatus["kind"];

const workspaceStatusIcon: Record<
	WorkspaceStatusKind,
	DisplayWorkspaceStatusType
> = {
	issue: "error",
	stopping_soon: "success",
	in_progress: "active",
	running: "success",
	stopped: "inactive",
};

const workspaceStatusClassName: Record<WorkspaceStatusKind, string> = {
	issue: "text-content-destructive",
	stopping_soon: "text-content-warning",
	in_progress: "text-content-secondary",
	running: "text-content-success",
	stopped: "text-content-destructive",
};

const getCostNotes = (cost: OverviewCost, isSubagent: boolean): string[] => {
	if (cost === "unavailable") {
		return [];
	}
	const notes: string[] = [];
	if (isSubagent) {
		notes.push("Covers the whole chat");
	}
	const unpriced = cost.unpriced_request_count;
	if (unpriced > 0) {
		notes.push(
			`Excludes unpriced usage from ${unpriced} request${unpriced === 1 ? "" : "s"}`,
		);
	}
	return notes;
};
