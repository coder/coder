import { cn } from "cn";
import { RefreshCwIcon, RotateCcwIcon, XIcon } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { WorkspaceAgent } from "#/api/typesGenerated";
import { type AlertColor, severityIcons } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { Link } from "#/components/Link/Link";
import { docs } from "#/utils/docs";
import type { ConnectionStatus } from "./types";

type WorkspaceTerminalAlertsProps = {
	agent: WorkspaceAgent | undefined;
	status: ConnectionStatus;
	/** Exit code of the session's process, when it has exited and it is known. */
	exitCode: number | undefined;
	/** Omit to leave the Restart button out of the exited notice. */
	onRestart?: () => void;
	onAlertChange: () => void;
};

export const WorkspaceTerminalAlerts = ({
	agent,
	status,
	exitCode,
	onRestart,
	onAlertChange,
}: WorkspaceTerminalAlertsProps) => {
	const lifecycleState = agent?.lifecycle_state;
	const [prevLifecycleState, setPrevLifecycleState] = useState(lifecycleState);
	const [showLoadedScriptsAlert, setShowLoadedScriptsAlert] = useState(false);
	if (prevLifecycleState !== lifecycleState) {
		setShowLoadedScriptsAlert(
			prevLifecycleState === "starting" && lifecycleState === "ready",
		);
		setPrevLifecycleState(lifecycleState);
	}

	// MutationObserver triggers onAlertChange after DOM updates so
	// the terminal can refit once alert height changes.
	const wrapperRef = useRef<HTMLDivElement>(null);
	useEffect(() => {
		if (!wrapperRef.current) {
			return;
		}
		const observer = new MutationObserver(onAlertChange);
		observer.observe(wrapperRef.current, { childList: true });

		return () => {
			observer.disconnect();
		};
	}, [onAlertChange]);

	return (
		<div ref={wrapperRef}>
			{status === "exited" ? (
				<ExitedAlert exitCode={exitCode} onRestart={onRestart} />
			) : status === "disconnected" ? (
				<DisconnectedAlert />
			) : lifecycleState === "start_error" ? (
				<ErrorScriptAlert />
			) : lifecycleState === "starting" ? (
				<LoadingScriptsAlert />
			) : lifecycleState === "ready" && showLoadedScriptsAlert ? (
				<LoadedScriptsAlert />
			) : null}
		</div>
	);
};

type ExitedAlertProps = {
	exitCode: number | undefined;
	onRestart: (() => void) | undefined;
};

const ExitedAlert: React.FC<ExitedAlertProps> = ({ exitCode, onRestart }) => {
	return (
		<TerminalAlert
			severity={
				exitCode === undefined ? "info" : exitCode === 0 ? "success" : "error"
			}
			actions={
				onRestart && (
					<Button variant="outline" size="sm" onClick={onRestart}>
						<RotateCcwIcon />
						Restart
					</Button>
				)
			}
		>
			{exitCode === undefined
				? "The process exited."
				: `The process exited with code ${exitCode}.`}
		</TerminalAlert>
	);
};

const ErrorScriptAlert: React.FC = () => {
	return (
		<TerminalAlert
			severity="warning"
			dismissible
			actions={<RefreshSessionButton />}
		>
			The workspace{" "}
			<Link
				title="startup script has exited with an error"
				href={docs(
					"/admin/templates/troubleshooting#startup-script-exited-with-an-error",
				)}
				target="_blank"
				rel="noreferrer"
				className="mx-0"
			>
				startup script has exited with an error
			</Link>
			, we recommend reloading this session and{" "}
			<Link
				title=" debugging the startup script"
				href={docs("/admin/templates/troubleshooting#startup-script-issues")}
				target="_blank"
				rel="noreferrer"
			>
				debugging the startup script
			</Link>{" "}
			because{" "}
			<Link
				title="your workspace may be incomplete."
				href={docs(
					"/admin/templates/troubleshooting#your-workspace-may-be-incomplete",
				)}
				target="_blank"
				rel="noreferrer"
			>
				your workspace may be incomplete.
			</Link>{" "}
		</TerminalAlert>
	);
};

const LoadingScriptsAlert: React.FC = () => {
	return (
		<TerminalAlert
			dismissible
			severity="info"
			actions={<RefreshSessionButton />}
		>
			Startup scripts are still running. You can continue using this terminal,
			but{" "}
			<Link
				title="your workspace may be incomplete."
				href={docs(
					"/admin/templates/troubleshooting#your-workspace-may-be-incomplete",
				)}
				target="_blank"
				rel="noreferrer"
			>
				{" "}
				your workspace may be incomplete.
			</Link>
		</TerminalAlert>
	);
};

const LoadedScriptsAlert: React.FC = () => {
	return (
		<TerminalAlert
			severity="success"
			dismissible
			actions={<RefreshSessionButton />}
		>
			Startup scripts have completed successfully. The workspace is ready but
			this{" "}
			<Link
				title="session was started before the startup scripts finished"
				href={docs(
					"/admin/templates/troubleshooting#your-workspace-may-be-incomplete",
				)}
				target="_blank"
				rel="noreferrer"
			>
				session was started before the startup script finished.
			</Link>{" "}
			To ensure your shell environment is up-to-date, we recommend reloading
			this session.
		</TerminalAlert>
	);
};

type TerminalAlertProps = {
	severity: AlertColor;
	dismissible?: boolean;
	actions?: React.ReactNode;
	children: React.ReactNode;
};

const TerminalAlert: React.FC<TerminalAlertProps> = ({
	severity,
	dismissible,
	actions,
	children,
}) => {
	const [dismissed, setDismissed] = useState(false);
	if (dismissed) {
		return null;
	}

	const {
		icon: Icon,
		className: iconClassName,
		label,
	} = severityIcons[severity];
	return (
		<div
			role="alert"
			className={cn(
				"flex items-center gap-3 px-4 py-2 text-sm",
				"border-t border-border bg-surface-secondary",
			)}
		>
			<Icon className={cn("size-icon-sm shrink-0", iconClassName)} />
			<div className="min-w-0 flex-1">
				<span className="sr-only">{label}: </span>
				{children}
			</div>
			{actions}
			{dismissible && (
				<Button
					variant="subtle"
					size="icon"
					onClick={() => setDismissed(true)}
					aria-label="Dismiss"
				>
					<XIcon />
				</Button>
			)}
		</div>
	);
};

// Since the terminal connection is always trying to reconnect, we show this
// alert to indicate that the terminal is trying to connect.
const DisconnectedAlert: React.FC = () => {
	return (
		<TerminalAlert severity="info" actions={<RefreshSessionButton />}>
			Trying to connect...
		</TerminalAlert>
	);
};

const RefreshSessionButton: React.FC = () => {
	const [isRefreshing, setIsRefreshing] = useState(false);

	return (
		<Button
			disabled={isRefreshing}
			variant="outline"
			size="sm"
			onClick={() => {
				setIsRefreshing(true);
				location.reload();
			}}
		>
			<RefreshCwIcon className={cn(isRefreshing && "animate-spin")} />
			{isRefreshing ? "Refreshing session..." : "Refresh session"}
		</Button>
	);
};
