import { useState } from "react";
import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";
import type { UserRightPanelTab } from "../../utils/rightPanelTabs";
import { useTabPanelState } from "../ChatsSidebar/tabs/SidebarTabView";
import { getPreviewUnavailableMessage } from "./previewAvailability";
import { WatchedPreviewFrame } from "./WatchedPreviewFrame";

type PreviewPanelProps = {
	workspace: Workspace;
	agent: WorkspaceAgent | undefined;
	tab: Extract<UserRightPanelTab, { kind: "preview" }>;
	/** Changing it loads the preview again. */
	reloadCount: number;
	onAllowDialogsAndDownloads: (() => void) | undefined;
};

/** Shows a port or file preview that the agent opened with `open_preview`. */
export const PreviewPanel: React.FC<PreviewPanelProps> = ({
	workspace,
	agent,
	tab,
	reloadCount,
	onAllowDialogsAndDownloads,
}) => {
	const { isActive, isPanelOpen } = useTabPanelState();
	// Load the preview once the tab is first shown, so restored tabs do not
	// each load on page load. The frame then stays mounted to keep its state.
	const [activated, setActivated] = useState(false);
	if (isActive && isPanelOpen && !activated) {
		setActivated(true);
	}

	const unavailableMessage = getPreviewUnavailableMessage({
		workspaceStatus: workspace.latest_build.status,
		agentStatus: agent?.status,
	});
	if (unavailableMessage) {
		return (
			<div className="flex h-full items-center justify-center px-6 text-center text-xs text-content-secondary">
				{unavailableMessage}
			</div>
		);
	}
	if (!activated) {
		return null;
	}

	return (
		<WatchedPreviewFrame
			workspaceId={tab.workspaceId}
			preview={{
				agent_name: tab.agentName,
				preview_slug: tab.slug,
				url_path: tab.urlPath,
			}}
			title={tab.label}
			restrictSandbox={tab.autoOpened ?? false}
			onAllowDialogsAndDownloads={onAllowDialogsAndDownloads}
			visible={isActive && isPanelOpen}
			reloadCount={reloadCount}
		/>
	);
};
