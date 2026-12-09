import type { Workspace, WorkspaceAgentStatus } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import type { DesktopConnectionStatus } from "../../hooks/useDesktopConnection";
import { DesktopToolbar, type ScaleMode } from "./DesktopToolbar";
import {
	DesktopWorkspaceState,
	type DesktopWorkspaceStateProps,
	isDesktopReachable,
} from "./DesktopWorkspaceState";

export type DesktopSessionViewProps = Omit<
	DesktopWorkspaceStateProps,
	"workspace"
> & {
	status: DesktopConnectionStatus;
	/** Undefined until the chat's workspace has loaded. */
	workspace: Workspace | undefined;
	agentStatus: WorkspaceAgentStatus | undefined;
	reconnect: () => void;
	attach: (container: HTMLElement) => void;
	scaleMode: ScaleMode;
	onScaleModeChange: (mode: ScaleMode) => void;
	isControlling: boolean;
	onTakeControl: () => void;
	onReleaseControl: () => void;
	onPopOut?: () => void;
	isPoppedOut?: boolean;
};

const LOADING_MESSAGES: Partial<Record<DesktopConnectionStatus, string>> = {
	idle: "Initializing desktop...",
	connecting: "Connecting to desktop...",
	disconnected: "Desktop disconnected. Reconnecting...",
};

/**
 * Shared desktop session presentation used by both the embedded `DesktopPanel`
 * and the standalone `DesktopPopoutPage`.
 */
export const DesktopSessionView: React.FC<DesktopSessionViewProps> = ({
	status,
	workspace,
	agentStatus,
	onStartWorkspace,
	isStartingWorkspace,
	reconnect,
	attach,
	scaleMode,
	onScaleModeChange,
	isControlling,
	onTakeControl,
	onReleaseControl,
	onPopOut,
	isPoppedOut = false,
}) => {
	if (
		workspace !== undefined &&
		!isDesktopReachable(workspace.latest_build.status, agentStatus)
	) {
		return (
			<DesktopWorkspaceState
				workspace={workspace}
				onStartWorkspace={onStartWorkspace}
				isStartingWorkspace={isStartingWorkspace}
			/>
		);
	}

	const loadingMessage = LOADING_MESSAGES[status];
	if (loadingMessage) {
		return (
			<div className="flex h-full flex-col items-center justify-center gap-2 text-content-secondary">
				<Spinner loading className="size-6" />
				<span className="text-sm">{loadingMessage}</span>
			</div>
		);
	}

	if (status === "error") {
		return (
			<div className="flex h-full flex-col items-center justify-center gap-3 text-content-secondary">
				<span className="text-center text-sm">
					Failed to connect to the desktop session. The agent may not be
					connected or the desktop environment may not be available.
				</span>
				<Button variant="outline" size="sm" onClick={reconnect}>
					Reconnect
				</Button>
			</div>
		);
	}

	// status === "connected"
	return (
		<div className="flex size-full flex-col">
			<DesktopToolbar
				scaleMode={scaleMode}
				onScaleModeChange={onScaleModeChange}
				isControlling={isControlling}
				onTakeControl={onTakeControl}
				onReleaseControl={onReleaseControl}
				onPopOut={onPopOut}
				isPoppedOut={isPoppedOut}
			/>

			<div className="min-h-0 flex-1 overflow-hidden bg-surface-secondary">
				<div
					ref={(el) => {
						if (el) attach(el);
					}}
					className="size-full"
					inert={!isControlling ? true : undefined}
					role="application"
					aria-label={
						isControlling
							? "Remote desktop (interactive)"
							: "Remote desktop (view only, take control to interact)"
					}
				/>
			</div>
		</div>
	);
};
