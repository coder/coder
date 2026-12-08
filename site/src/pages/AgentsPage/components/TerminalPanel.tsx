import { useEffect, useEffectEvent, useRef, useState } from "react";
import { useQuery } from "react-query";
import { deploymentConfig } from "#/api/queries/deployment";
import { appearanceSettings } from "#/api/queries/users";
import { workspaceUsage } from "#/api/queries/workspaces";
import type * as TypesGen from "#/api/typesGenerated";
import { useProxy } from "#/contexts/ProxyContext";
import { useEmbeddedMetadata } from "#/hooks/useEmbeddedMetadata";
import { getTerminalConfig } from "#/modules/terminal/terminalConfig";
import type { ConnectionStatus } from "#/modules/terminal/types";
import {
	WorkspaceTerminal,
	type WorkspaceTerminalHandle,
} from "#/modules/terminal/WorkspaceTerminal";
import { WorkspaceTerminalAlerts } from "#/modules/terminal/WorkspaceTerminalAlerts";
import { openMaybePortForwardedURL } from "#/utils/portForward";
import { useTerminalClientSessionId } from "../context/TerminalClientSessionContext";
import { useTabPanelState } from "./ChatsSidebar/tabs/SidebarTabView";

/** Promote a freshly created terminal tab after this delay if no output has painted. */
const READY_FALLBACK_MS = 100;

/** Keeps a recently hidden terminal attached long enough for quick tab toggles. */
const TERMINAL_IDLE_DETACH_MS = 30_000;

type TerminalPanelProps = {
	chatId: string;
	reconnectionToken?: string;
	/** Command run when the PTY session is first created, such as a command app. */
	initialCommand?: string;
	/**
	 * Whether the tab is waiting for this terminal to be ready before it
	 * switches to it. A pending terminal holds live resources while hidden.
	 */
	isPending: boolean;
	/**
	 * Whether the terminal may take keyboard focus when its tab becomes
	 * active.
	 */
	canAutoFocus: boolean;
	/**
	 * Fires once the terminal is ready to be shown: the first output has
	 * painted, the connection dropped, the command exited, or a brief fallback
	 * timeout elapsed.
	 */
	onReady: () => void;
	/**
	 * Fires when the shell exits, with whether the terminal held keyboard
	 * focus. A terminal with an `initialCommand` does not fire it and shows an
	 * exit notice instead.
	 */
	onShellExit: (hadFocus: boolean) => void;
	workspace: TypesGen.Workspace;
	workspaceAgent: TypesGen.WorkspaceAgent;
};

export const TerminalPanel: React.FC<TerminalPanelProps> = ({
	chatId,
	reconnectionToken = chatId,
	initialCommand,
	isPending,
	canAutoFocus,
	onReady,
	onShellExit,
	workspace,
	workspaceAgent,
}) => {
	const { isActive, isPanelOpen } = useTabPanelState();

	// Whether this terminal should hold live xterm and WebSocket resources.
	const isHot = isPanelOpen && (isActive || isPending);

	const { proxy } = useProxy();
	const { metadata } = useEmbeddedMetadata();
	const terminalRef = useRef<WorkspaceTerminalHandle>(null);
	const panelRef = useRef<HTMLDivElement>(null);
	// Shared by every terminal in this chat and stable across remounts, so
	// reattaching to a live PTY keeps the same session ID while a reload or
	// switching chats starts a new one.
	const sessionId = useTerminalClientSessionId();
	const [isWarm, setIsWarm] = useState(isHot);
	const [connectionStatus, setConnectionStatus] =
		useState<ConnectionStatus>("initializing");
	const [exitCode, setExitCode] = useState<number>();
	const detachTerminal = useEffectEvent(() => {
		setIsWarm(false);
		setConnectionStatus("initializing");
	});

	useEffect(() => {
		if (isHot) {
			setIsWarm(true);
			return;
		}
		if (!isWarm) {
			return;
		}

		const timer = setTimeout(detachTerminal, TERMINAL_IDLE_DETACH_MS);
		return () => clearTimeout(timer);
	}, [isHot, isWarm]);

	const shouldMountTerminal = isHot || isWarm;
	const hasSignaledReadyRef = useRef(false);
	const signalReady = () => {
		if (hasSignaledReadyRef.current) {
			return;
		}
		hasSignaledReadyRef.current = true;
		onReady();
	};
	const handleStatusChange = (status: ConnectionStatus) => {
		if (status === "exited" && initialCommand === undefined) {
			onShellExit(panelRef.current?.contains(document.activeElement) ?? false);
			return;
		}
		setConnectionStatus(status);
		// A dropped connection or exited process may produce no output, so
		// signal readiness to surface the terminal alerts instead of waiting on
		// the fallback timer.
		if (status === "disconnected" || status === "exited") {
			signalReady();
		}
	};
	const signalReadyFallback = useEffectEvent(signalReady);
	useEffect(() => {
		if (!shouldMountTerminal) {
			return;
		}

		const timer = setTimeout(signalReadyFallback, READY_FALLBACK_MS);
		return () => clearTimeout(timer);
	}, [shouldMountTerminal]);
	const config = useQuery(deploymentConfig());
	const appearanceSettingsQuery = useQuery(
		appearanceSettings(metadata.userAppearance),
	);
	const terminalConfig = getTerminalConfig(
		config.data,
		appearanceSettingsQuery.data,
		proxy.preferredPathAppURL,
	);

	useQuery(
		workspaceUsage({
			usageApp: "reconnecting-pty",
			connectionStatus,
			workspaceId: shouldMountTerminal ? workspace.id : undefined,
			agentId: shouldMountTerminal ? workspaceAgent.id : undefined,
		}),
	);

	const handleOpenLink = (uri: string) => {
		openMaybePortForwardedURL(
			uri,
			proxy.preferredWildcardHostname,
			workspaceAgent.name,
			workspace.name,
			workspace.owner_name,
		);
	};

	const handleTerminalError = (error: Error) => {
		console.error("WebSocket failed:", error);
	};

	const handleAlertChange = () => {
		terminalRef.current?.refit();
	};

	return (
		<div ref={panelRef} className="flex h-full min-h-0 flex-col">
			<div className="min-h-0 flex-1">
				{shouldMountTerminal && (
					<WorkspaceTerminal
						ref={terminalRef}
						agentId={workspaceAgent.id}
						operatingSystem={workspaceAgent.operating_system}
						isVisible={shouldMountTerminal}
						// Gate on active-tab status, not just connect, so a tab
						// connecting off screen does not steal focus from the user.
						// oxlint-disable-next-line jsx-a11y/no-autofocus -- The visible terminal takes keyboard input when its tab becomes active.
						autoFocus={isPanelOpen && isActive && canAutoFocus}
						onStatusChange={handleStatusChange}
						onExit={setExitCode}
						onContentReady={signalReady}
						onError={handleTerminalError}
						reconnectionToken={reconnectionToken}
						sessionId={sessionId}
						initialCommand={initialCommand}
						baseUrl={terminalConfig.baseUrl}
						terminalFontFamily={terminalConfig.fontFamily}
						terminalFontSize={terminalConfig.fontSize}
						renderer={terminalConfig.renderer}
						onOpenLink={handleOpenLink}
						loading={config.isLoading || appearanceSettingsQuery.isLoading}
						testId="agents-sidebar-terminal"
					/>
				)}
			</div>
			<WorkspaceTerminalAlerts
				agent={workspaceAgent}
				status={connectionStatus}
				exitCode={exitCode}
				onAlertChange={handleAlertChange}
			/>
		</div>
	);
};
