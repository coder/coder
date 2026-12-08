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
import { getAgentStartupState } from "../utils/agentStartupState";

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

export function getWorkspaceStatus(
	workspace: Workspace,
	agent?: WorkspaceAgent | null,
): { effectiveType: DisplayWorkspaceStatusType; statusLabel: string } {
	let { type, text } = getDisplayWorkspaceStatus(
		workspace.latest_build.status,
		workspace.latest_build.job,
	);

	const startup = getAgentStartupState(workspace, agent);
	if (startup === "preparing") {
		type = "active";
		text = "Preparing";
	} else if (startup === "failed") {
		type = "warning";
		text = "Startup failed";
	}

	const effectiveType = workspace.health.healthy ? type : "warning";
	const statusLabel = workspace.health.healthy
		? `Workspace ${text.toLowerCase()}`
		: `Workspace ${text.toLowerCase()} (unhealthy)`;
	return { effectiveType, statusLabel };
}
