import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";

/**
 * The agent's startup progress in a running workspace. Undefined when the
 * workspace is not running, has no agent, or the agent is in any other
 * lifecycle state, such as ready.
 */
export const getAgentStartupState = (
	workspace: Workspace,
	agent?: WorkspaceAgent | null,
): "preparing" | "failed" | undefined => {
	if (workspace.latest_build.status !== "running") {
		return undefined;
	}
	switch (agent?.lifecycle_state) {
		case "created":
		case "starting":
			return "preparing";
		case "start_error":
		case "start_timeout":
			return "failed";
		default:
			return undefined;
	}
};
