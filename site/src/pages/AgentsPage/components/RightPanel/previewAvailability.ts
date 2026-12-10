import type {
	WorkspaceAgentStatus,
	WorkspaceStatus,
} from "#/api/typesGenerated";

/**
 * Returns why a preview cannot load, or undefined when the workspace is
 * running and the agent is connected.
 */
export function getPreviewUnavailableMessage({
	workspaceStatus,
	agentStatus,
	subject = "The preview",
}: {
	workspaceStatus: WorkspaceStatus;
	agentStatus: WorkspaceAgentStatus | undefined;
	subject?: string;
}): string | undefined {
	switch (workspaceStatus) {
		case "stopped":
			return `${subject} will be available once the workspace is started.`;
		case "starting":
			return `${subject} will be available once the workspace finishes starting.`;
		case "pending":
			return `${subject} is unavailable while the workspace build is queued.`;
		case "stopping":
			return `${subject} is unavailable while the workspace is stopping.`;
		case "canceling":
			return `${subject} is unavailable while the workspace build is canceling.`;
		case "canceled":
			return `${subject} is unavailable because the last workspace build was canceled.`;
		case "failed":
			return `${subject} is unavailable because the last workspace build failed.`;
		case "deleting":
			return `${subject} is unavailable while the workspace is being deleted.`;
		case "deleted":
			return `${subject} is unavailable because the workspace has been deleted.`;
		case "running":
			break;
		default: {
			const _exhaustive: never = workspaceStatus;
			return _exhaustive;
		}
	}

	if (!agentStatus) {
		return `${subject} is unavailable because the workspace has no agent.`;
	}

	switch (agentStatus) {
		case "connected":
			return undefined;
		case "connecting":
			return `${subject} will be available once the workspace agent finishes connecting.`;
		case "disconnected":
			return `${subject} will be available once the workspace agent reconnects.`;
		case "timeout":
			return `${subject} will be available once the workspace agent connects. It is taking longer than expected. If it does not connect, try restarting the workspace.`;
		default: {
			const _exhaustive: never = agentStatus;
			return _exhaustive;
		}
	}
}
