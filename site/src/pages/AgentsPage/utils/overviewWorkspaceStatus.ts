import dayjs, { type Dayjs } from "dayjs";
import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";
import { isRequiredStopSoon, isShutdownSoon } from "#/utils/schedule";
import { humanDurationShort } from "#/utils/time";
import { getDisplayWorkspaceStatus } from "#/utils/workspace";
import { getAgentStartupState } from "./agentStartupState";

const MINUTE_MS = 60_000;

/** The workspace state the overview card shows. `label` is display text. */
export type OverviewWorkspaceStatus = {
	kind: "issue" | "stopping_soon" | "in_progress" | "running" | "stopped";
	label: string;
};

/**
 * The overview card's workspace status. An issue outranks an upcoming stop,
 * which outranks the plain running state.
 */
export const getOverviewWorkspaceStatus = (
	workspace: Workspace,
	agent: WorkspaceAgent | undefined,
	now: Dayjs,
): OverviewWorkspaceStatus => {
	const build = workspace.latest_build;
	const { text } = getDisplayWorkspaceStatus(build.status, build.job);
	switch (build.status) {
		case "failed":
			return { kind: "issue", label: text };
		case "stopped":
		case "canceled":
		case "deleted":
			return { kind: "stopped", label: text };
		case "running":
			break;
		default:
			return { kind: "in_progress", label: text };
	}

	const startup = getAgentStartupState(workspace, agent);
	if (startup === "failed") {
		return { kind: "issue", label: "Startup failed" };
	}
	// The API reports an agent that has not connected yet as unhealthy, so a
	// workspace that is still starting up is not an issue.
	const isPreparing = startup === "preparing";
	if (!isPreparing && !workspace.health.healthy) {
		return { kind: "issue", label: "Unhealthy" };
	}

	if (build.deadline) {
		const untilStop = dayjs(build.deadline).diff(now);
		if (untilStop <= 0) {
			return { kind: "in_progress", label: "Stopping" };
		}
		if (isShutdownSoon(workspace, now) || isRequiredStopSoon(workspace, now)) {
			// Rounds up, so the last minute reads "1m" and not "0s".
			const minutes = Math.ceil(untilStop / MINUTE_MS);
			return {
				kind: "stopping_soon",
				label: `Stops in ${humanDurationShort(minutes * MINUTE_MS)}`,
			};
		}
	}

	return isPreparing
		? { kind: "in_progress", label: "Preparing" }
		: { kind: "running", label: text };
};
