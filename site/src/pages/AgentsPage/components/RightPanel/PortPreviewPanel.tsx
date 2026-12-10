import { ExternalLinkIcon, NetworkIcon } from "lucide-react";
import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { WorkspaceIframe } from "#/modules/apps/WorkspaceAppFrame";
import { portForwardURL } from "#/utils/portForward";
import type { UserRightPanelTab } from "../../utils/rightPanelTabs";
import { getPreviewUnavailableMessage } from "./previewAvailability";

export const PortPreviewPanel: React.FC<{
	workspace: Workspace;
	agent: WorkspaceAgent | undefined;
	host: string;
	tab: Extract<UserRightPanelTab, { kind: "port" }>;
}> = ({ workspace, agent, host, tab }) => {
	const url = agent
		? portForwardURL(
				host,
				tab.port,
				agent.name,
				workspace.name,
				workspace.owner_name,
				tab.protocol,
			)
		: "#";
	const unavailableMessage = getUnavailableMessage({
		workspace,
		host,
		agent,
		url,
	});

	return (
		<div className="flex h-full min-h-0 flex-col">
			<div className="flex shrink-0 items-center gap-2 border-b bg-surface-secondary px-2 py-1 text-xs text-content-secondary">
				<NetworkIcon className="size-3.5 shrink-0" />
				<span className="min-w-0 truncate text-content-primary">
					{tab.label}
				</span>
				<div className="flex-1" />
				{unavailableMessage ? (
					<Button
						size="icon"
						variant="subtle"
						disabled
						aria-label="Open port in new tab"
					>
						<ExternalLinkIcon />
					</Button>
				) : (
					<Button size="icon" variant="subtle" asChild>
						<a
							href={url}
							target="_blank"
							rel="noreferrer"
							aria-label="Open port in new tab"
						>
							<ExternalLinkIcon />
						</a>
					</Button>
				)}
			</div>
			{unavailableMessage ? (
				<div className="flex min-h-0 flex-1 items-center justify-center px-6 text-center text-xs text-content-secondary">
					{unavailableMessage}
				</div>
			) : (
				<WorkspaceIframe src={url} title={tab.label} />
			)}
		</div>
	);
};

function getUnavailableMessage({
	workspace,
	host,
	agent,
	url,
}: {
	workspace: Workspace;
	host: string;
	agent: WorkspaceAgent | undefined;
	url: string;
}): string | undefined {
	if (host.trim() === "") {
		return "Port previews require a wildcard access URL.";
	}
	const workspaceUnavailableMessage = getPreviewUnavailableMessage({
		workspaceStatus: workspace.latest_build.status,
		agentStatus: agent?.status,
		subject: "Port preview",
	});
	if (workspaceUnavailableMessage) {
		return workspaceUnavailableMessage;
	}
	if (url === "#") {
		return "The wildcard access URL produced an invalid preview URL. Check the deployment's wildcard access URL configuration.";
	}
	return undefined;
}
