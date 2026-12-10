import dayjs from "dayjs";
import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";
import { isRequiredStopSoon, isShutdownSoon } from "#/utils/schedule";
import { humanDurationShort } from "#/utils/time";
import {
	getDisplayWorkspaceStatus,
	getWorkspaceAgents,
} from "#/utils/workspace";
import { getAgentStartupStatus } from "../components/StatusIcon";

const MINUTE_MS = 60_000;

/** The five groups the overview card shows a workspace in. */
export type OverviewWorkspaceStatus = {
	kind: "issue" | "stopping_soon" | "in_progress" | "running" | "stopped";
	label: string;
};

/**
 * Whether the workspace is unhealthy only because agents have not connected
 * yet. Every start passes through this, so it is not a problem to report.
 */
export const isAwaitingAgentConnection = (workspace: Workspace): boolean => {
	const agents = getWorkspaceAgents(workspace);
	const failing = workspace.health.failing_agents;
	return (
		failing.length > 0 &&
		failing.every(
			(id) => agents.find((agent) => agent.id === id)?.status === "connecting",
		)
	);
};

/**
 * Groups a workspace for the overview card. A running workspace reports the
 * most urgent thing about it: an issue first, then a stop that is near, then
 * an agent that is still starting.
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
	const isAwaitingAgents = isAwaitingAgentConnection(workspace);
	if (!workspace.health.healthy && !isAwaitingAgents) {
		return { kind: "issue", label: "Unhealthy" };
	}
	if (deadline) {
		const untilStop = dayjs(deadline).diff(now);
		if (untilStop <= 0) {
			return { kind: "in_progress", label: "Stopping" };
		}
		if (
			isShutdownSoon(workspace, dayjs(now)) ||
			isRequiredStopSoon(workspace, dayjs(now))
		) {
			// Rounds up to whole minutes, so the label shows no seconds and the
			// last minute reads "1m".
			const minutes = Math.ceil(untilStop / MINUTE_MS);
			return {
				kind: "stopping_soon",
				label: `Stops in ${humanDurationShort(minutes * MINUTE_MS)}`,
			};
		}
	}
	if (startup) {
		return { kind: "in_progress", label: startup.text };
	}
	// The chat may not know its agent yet: a restart gives the workspace new
	// agents, and the chat finds its own a moment later.
	if (isAwaitingAgents) {
		return { kind: "in_progress", label: "Preparing" };
	}
	return { kind: "running", label };
};
