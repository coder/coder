import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";
import { getDisplayWorkspaceStatus } from "#/utils/workspace";
import { getAgentStartupStatus } from "../components/StatusIcon";

const STOPPING_SOON_MINUTES = 60;

/** The five groups the overview card shows a workspace in. */
export type OverviewWorkspaceStatus = {
	kind: "issue" | "stopping_soon" | "in_progress" | "running" | "stopped";
	label: string;
};

/**
 * Groups a workspace for the overview card. A running workspace reports the
 * most urgent thing about it: an issue first, then a deadline under an hour
 * away, then an agent that is still starting.
 */
export const getOverviewWorkspaceStatus = (
	workspace: Workspace,
	agent: WorkspaceAgent | undefined,
	now: number,
): OverviewWorkspaceStatus => {
	const { status, job, deadline } = workspace.latest_build;
	const label = getDisplayWorkspaceStatus(status, job).text;
	if (status === "failed") {
		return { kind: "issue", label };
	}
	if (status === "stopped" || status === "canceled" || status === "deleted") {
		return { kind: "stopped", label };
	}
	if (status !== "running") {
		return { kind: "in_progress", label };
	}

	const startup = getAgentStartupStatus(workspace, agent);
	if (startup?.type === "warning") {
		return { kind: "issue", label: startup.text };
	}
	if (!workspace.health.healthy) {
		return { kind: "issue", label: "Unhealthy" };
	}
	if (deadline) {
		const minutesLeft = Math.ceil((Date.parse(deadline) - now) / 60_000);
		if (minutesLeft < STOPPING_SOON_MINUTES) {
			return {
				kind: "stopping_soon",
				label: `Stops in ${Math.max(1, minutesLeft)}m`,
			};
		}
	}
	if (startup) {
		return { kind: "in_progress", label: startup.text };
	}
	return { kind: "running", label };
};
