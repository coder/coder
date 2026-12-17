import {
	MonitorDotIcon,
	MonitorIcon,
	MonitorPauseIcon,
	MonitorXIcon,
} from "lucide-react";
import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";
import {
	type DisplayWorkspaceStatusType,
	getDisplayWorkspaceStatus,
} from "#/utils/workspace";

const iconMap: Record<
	DisplayWorkspaceStatusType,
	React.FC<{ className?: string }>
> = {
	success: MonitorIcon,
	active: MonitorDotIcon,
	inactive: MonitorPauseIcon,
	error: MonitorXIcon,
	danger: MonitorXIcon,
	warning: MonitorXIcon,
};

export const StatusIcon: React.FC<{
	type: DisplayWorkspaceStatusType;
	className?: string;
}> = ({ type, className = "size-3" }) => {
	const Icon = iconMap[type];
	return <Icon className={className} />;
};

/**
 * What the agent's startup adds to a running workspace's status: "active"
 * while the startup scripts run, "warning" once they fail or time out.
 */
export function getAgentStartupStatus(
	workspace: Workspace,
	agent?: WorkspaceAgent | null,
): { type: "active" | "warning"; text: string } | undefined {
	if (workspace.latest_build.status !== "running") {
		return undefined;
	}
	switch (agent?.lifecycle_state) {
		case "created":
		case "starting":
			return { type: "active", text: "Preparing" };
		case "start_error":
		case "start_timeout":
			return { type: "warning", text: "Startup failed" };
		default:
			return undefined;
	}
}

export function getWorkspaceStatus(
	workspace: Workspace,
	agent?: WorkspaceAgent | null,
): { effectiveType: DisplayWorkspaceStatusType; statusLabel: string } {
	const { type, text } =
		getAgentStartupStatus(workspace, agent) ??
		getDisplayWorkspaceStatus(
			workspace.latest_build.status,
			workspace.latest_build.job,
		);

	const effectiveType = workspace.health.healthy ? type : "warning";
	const statusLabel = workspace.health.healthy
		? `Workspace ${text.toLowerCase()}`
		: `Workspace ${text.toLowerCase()} (unhealthy)`;
	return { effectiveType, statusLabel };
}
