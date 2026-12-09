import { useEffect, useState } from "react";
import { useQuery } from "react-query";
import { useParams } from "react-router";
import { chat } from "#/api/queries/chats";
import { workspaceById } from "#/api/queries/workspaces";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { getWorkspaceAgent } from "../components/ChatConversation/chatHelpers";
import { useWorkspaceWatch } from "../components/ChatConversation/useWorkspaceWatch";
import {
	DesktopSessionView,
	type DesktopSessionViewProps,
} from "../components/RightPanel/DesktopSessionView";
import type { ScaleMode } from "../components/RightPanel/DesktopToolbar";
import {
	isDesktopReachable,
	useStartDesktopWorkspace,
} from "../components/RightPanel/DesktopWorkspaceState";
import { useDesktopConnection } from "../hooks/useDesktopConnection";
import { useZoomShortcuts } from "../hooks/useZoomShortcuts";

export default function DesktopPopoutPage() {
	const { agentId } = useParams() as { agentId: string };
	const [isControlling, setIsControlling] = useState(false);

	// The pop-out renders outside the chat page, so it resolves the
	// chat's workspace itself and keeps it live through the same watch.
	const chatQuery = useQuery(chat(agentId));
	const workspaceId = chatQuery.data?.workspace_id;
	const chatAgentId = chatQuery.data?.agent_id;
	const workspaceQuery = useQuery({
		...workspaceById(workspaceId ?? ""),
		enabled: Boolean(workspaceId),
	});
	useWorkspaceWatch({ workspaceId, agentId, chatAgentId });
	const workspace = workspaceQuery.data;
	const workspaceAgent = getWorkspaceAgent(workspace, chatAgentId);
	const { startWorkspace, isStartingWorkspace } =
		useStartDesktopWorkspace(workspace);

	// Same gating as DesktopPanel: dial only while the agent is connected
	// so a stopped workspace tears the session down and a restarted one
	// reconnects on its own.
	const { status, reconnect, attach, scaleViewport, setScaleViewport } =
		useDesktopConnection({
			chatId: agentId,
			activated:
				workspace !== undefined &&
				isDesktopReachable(
					workspace.latest_build.status,
					workspaceAgent?.status,
				),
			initialScaleViewport: true,
		});
	const scaleMode: ScaleMode = scaleViewport ? "fit" : "native";
	const setScaleMode = (mode: ScaleMode) => setScaleViewport(mode === "fit");

	// BroadcastChannel for parent window communication.
	useEffect(() => {
		const channel = new BroadcastChannel(`coder-desktop-${agentId}`);

		channel.postMessage({ type: "popout-opened" });

		// Retry in case the parent's listener registered after this message.
		const retryTimer = setTimeout(() => {
			channel.postMessage({ type: "popout-opened" });
		}, 300);

		channel.addEventListener("message", (event) => {
			if (event.data?.type === "bring-back") {
				close();
			}
		});

		const handleBeforeUnload = () => {
			channel.postMessage({ type: "popout-closed" });
		};
		addEventListener("beforeunload", handleBeforeUnload);

		return () => {
			clearTimeout(retryTimer);
			handleBeforeUnload();
			removeEventListener("beforeunload", handleBeforeUnload);
			channel.close();
		};
	}, [agentId]);

	useZoomShortcuts(setScaleMode);

	return (
		<DesktopPopoutPageView
			status={status}
			workspace={workspace}
			workspaceError={
				chatQuery.error ??
				workspaceQuery.error ??
				(chatQuery.isSuccess && !workspaceId
					? new Error("This chat has no workspace.")
					: undefined)
			}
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
		/>
	);
}

export type DesktopPopoutPageViewProps = Omit<
	DesktopSessionViewProps,
	"onPopOut" | "isPoppedOut"
> & {
	/** Set when the chat or its workspace could not be loaded. */
	workspaceError?: unknown;
};

export const DesktopPopoutPageView: React.FC<DesktopPopoutPageViewProps> = ({
	workspaceError,
	...sessionProps
}) => {
	if (workspaceError) {
		return (
			<div className="flex h-screen w-screen items-center justify-center bg-surface-primary p-6">
				<ErrorAlert error={workspaceError} />
			</div>
		);
	}

	return (
		<div className="h-screen w-screen overflow-hidden bg-surface-primary">
			<DesktopSessionView {...sessionProps} isPoppedOut />
		</div>
	);
};
