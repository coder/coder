import { ExternalLinkIcon } from "lucide-react";
import { useEffect, useState } from "react";
import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { useDesktopConnection } from "../../hooks/useDesktopConnection";
import { useZoomShortcuts } from "../../hooks/useZoomShortcuts";
import { useTabPanelState } from "../ChatsSidebar/tabs/SidebarTabView";
import {
	DesktopSessionView,
	type DesktopSessionViewProps,
} from "./DesktopSessionView";
import type { ScaleMode } from "./DesktopToolbar";
import {
	isDesktopReachable,
	useStartDesktopWorkspace,
} from "./DesktopWorkspaceState";

type DesktopPanelProps = {
	chatId: string;
	workspace: Workspace;
	/** Absent while the workspace is stopped or rebuilding. */
	workspaceAgent: WorkspaceAgent | undefined;
};

export const DesktopPanel: React.FC<DesktopPanelProps> = ({
	chatId,
	workspace,
	workspaceAgent,
}) => {
	const { isActive } = useTabPanelState();

	// Delay the VNC connection until the desktop tab is first selected.
	// Once activated, the connection stays alive even when the tab is
	// switched away.
	const [activated, setActivated] = useState(false);
	if (isActive && !activated) {
		setActivated(true);
	}

	const { startWorkspace, isStartingWorkspace } =
		useStartDesktopWorkspace(workspace);

	const [isControlling, setIsControlling] = useState(false);
	if (!isActive && isControlling) {
		setIsControlling(false);
	}

	const [isPoppedOut, setIsPoppedOut] = useState(false);

	// Gating the connection on the live workspace watch tears the session
	// down when the workspace stops and dials again as soon as the agent
	// reconnects, without manual retries.
	const { status, reconnect, attach, scaleViewport, setScaleViewport } =
		useDesktopConnection({
			chatId: isPoppedOut ? undefined : chatId,
			activated:
				activated &&
				!isPoppedOut &&
				isDesktopReachable(
					workspace.latest_build.status,
					workspaceAgent?.status,
				),
			initialScaleViewport: true,
		});
	const scaleMode: ScaleMode = scaleViewport ? "fit" : "native";
	const setScaleMode = (mode: ScaleMode) => setScaleViewport(mode === "fit");

	useZoomShortcuts(setScaleMode, isActive);

	// Listen for BroadcastChannel messages from the pop-out window.
	useEffect(() => {
		const channel = new BroadcastChannel(`coder-desktop-${chatId}`);

		channel.addEventListener("message", (event) => {
			if (event.data?.type === "popout-opened") {
				setIsPoppedOut(true);
				setIsControlling(false);
			} else if (event.data?.type === "popout-closed") {
				setIsPoppedOut(false);
			}
		});

		return () => channel.close();
	}, [chatId]);

	const handlePopOut = () => {
		const width = Math.round(screen.availWidth * 0.5);
		const height = Math.round(screen.availHeight * 0.5);
		const left = Math.round((screen.availWidth - width) / 2);
		const top = Math.round((screen.availHeight - height) / 2);
		open(
			`/agents/${chatId}/desktop`,
			`coder-desktop-${chatId}`,
			`popup,width=${width},height=${height},left=${left},top=${top}`,
		);
	};

	const handleBringBack = () => {
		const channel = new BroadcastChannel(`coder-desktop-${chatId}`);
		channel.postMessage({ type: "bring-back" });
		channel.close();
		setIsPoppedOut(false);
	};

	if (isPoppedOut) {
		return (
			<div
				className="flex h-full flex-col items-center justify-center gap-3 text-content-secondary"
				role="status"
			>
				<ExternalLinkIcon className="size-8" />
				<span className="text-sm">Desktop is open in a separate window.</span>
				<Button variant="outline" size="sm" onClick={handleBringBack}>
					Bring back
				</Button>
			</div>
		);
	}

	return (
		<DesktopPanelView
			status={status}
			workspace={workspace}
			agentStatus={workspaceAgent?.status}
			onStartWorkspace={startWorkspace}
			isStartingWorkspace={isStartingWorkspace}
			reconnect={reconnect}
			attach={attach}
			scaleMode={scaleMode}
			onScaleModeChange={setScaleMode}
			isControlling={isControlling}
			onTakeControl={() => setIsControlling(true)}
			onReleaseControl={() => setIsControlling(false)}
			onPopOut={handlePopOut}
		/>
	);
};

export type DesktopPanelViewProps = Omit<
	DesktopSessionViewProps,
	"workspace" | "onPopOut" | "isPoppedOut"
> & {
	workspace: Workspace;
	onPopOut: () => void;
};

export const DesktopPanelView: React.FC<DesktopPanelViewProps> = (props) => (
	<DesktopSessionView {...props} />
);
