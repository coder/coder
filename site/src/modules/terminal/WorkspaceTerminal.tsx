import { cn } from "cn";
import {
	useCallback,
	useEffect,
	useEffectEvent,
	useId,
	useImperativeHandle,
	useRef,
	useState,
} from "react";
import {
	ExponentialBackoff,
	type Websocket,
	WebsocketBuilder,
	WebsocketEvent,
} from "websocket-ts";
import {
	ContextMenu,
	ContextMenuContent,
	ContextMenuItem,
	ContextMenuTrigger,
} from "#/components/ContextMenu/ContextMenu";
import { toast } from "#/components/Toaster/toast";
import { useClipboard } from "#/hooks/useClipboard";
import { DEFAULT_TERMINAL_FONT_SIZE } from "#/theme/constants";
import { isMac, isPrimaryModifierPressed } from "#/utils/platform";
import { terminalWebsocketUrl } from "#/utils/terminal";
import { createGhosttyEmulator, loadGhostty } from "./ghosttyEmulator";
import type {
	TerminalEmulator,
	TerminalEmulatorKind,
	TerminalEmulatorOptions,
} from "./terminalEmulator";
import type { ConnectionStatus } from "./types";
import { createXtermEmulator } from "./xtermEmulator";

export type WorkspaceTerminalHandle = {
	refit: () => void;
};

type WorkspaceTerminalProps = {
	ref?: React.Ref<WorkspaceTerminalHandle>;
	agentId: string | undefined;
	operatingSystem?: string;
	className?: string;
	autoFocus?: boolean;
	canOpen?: boolean;
	initialCommand?: string;
	containerName?: string;
	containerUser?: string;
	onStatusChange?: (status: ConnectionStatus) => void;
	/**
	 * Called when the session's process exits, just before the status changes
	 * to `exited`. The exit code is undefined when the agent does not know it.
	 */
	onExit?: (exitCode: number | undefined) => void;
	onError?: (error: Error) => void;
	onContentReady?: () => void;
	reconnectionToken: string;
	/**
	 * The session ID correlates all logs, requests, and telemetry for this
	 * terminal session. Unlike the reconnection token, it is not persisted in
	 * the URL: a new page load (including a reload) is a new session.
	 */
	sessionId: string;
	baseUrl?: string;
	terminalFontFamily?: string;
	terminalFontSize?: number;
	renderer?: string;
	/** Ghostty loads on demand and falls back to xterm when it fails to start. */
	emulator: TerminalEmulatorKind;
	backgroundColor?: string;
	onOpenLink?: (uri: string) => void;
	loading?: boolean;
	errorMessage?: string;
	testId?: string;
};

const DEFAULT_TERMINAL_FONT_FAMILY = "monospace";
const ESCAPED_CARRIAGE_RETURN = "\x1b\r";
// Matches workspacesdk.ReconnectingPTYExitedCloseCode. The close reason is the
// decimal exit code, or empty when it is unknown.
const PROCESS_EXITED_CLOSE_CODE = 4000;

const encodeTerminalPayload = (payload: Record<string, number | string>) => {
	return new TextEncoder().encode(JSON.stringify(payload));
};

// Only publish an emulator after it opens. A cancelled load must not attach
// either the requested terminal or its fallback to a reused mount node.
function mountTerminal(
	kind: TerminalEmulatorKind,
	mountNode: HTMLElement,
	options: TerminalEmulatorOptions,
	{
		onChange,
		onFallback,
		onError,
	}: {
		onChange: (terminal: TerminalEmulator | undefined) => void;
		onFallback: (error: unknown) => void;
		onError: (error: Error) => void;
	},
) {
	let cancelled = false;
	let instance: TerminalEmulator | undefined;
	const open = async () => {
		if (kind === "ghostty") {
			try {
				const runtime = await loadGhostty();
				if (cancelled) {
					return;
				}
				instance = createGhosttyEmulator(runtime, mountNode, options);
			} catch (error) {
				if (cancelled) {
					return;
				}
				onFallback(error);
			}
		}
		instance ??= createXtermEmulator(mountNode, options);
		onChange(instance);
	};
	open().catch((error: unknown) => {
		if (!cancelled) {
			onError(error instanceof Error ? error : new Error(String(error)));
		}
	});
	return () => {
		cancelled = true;
		if (instance) {
			onChange(undefined);
			instance.dispose();
		}
	};
}

function useTerminalClipboard(
	terminalRef: React.RefObject<TerminalEmulator | undefined>,
) {
	const { copyToClipboard, readFromClipboard } = useClipboard();
	// Changing this callback would remount the emulator and reconnect the PTY.
	const copySelection = useCallback(() => {
		const selection = terminalRef.current?.getSelection();
		if (selection) {
			void copyToClipboard(selection);
		}
	}, [terminalRef, copyToClipboard]);

	const pasteIntoTerminal = async () => {
		const terminal = terminalRef.current;
		if (!terminal) {
			return;
		}
		try {
			const text = await readFromClipboard();
			if (text && terminalRef.current === terminal) {
				terminal.paste(text);
			}
		} catch (error) {
			toast.error("Failed to paste from clipboard");
			console.error(error);
		} finally {
			if (terminalRef.current === terminal) {
				terminal.focus();
			}
		}
	};
	const [hasSelection, setHasSelection] = useState(false);
	const handleContextMenuOpenChange = (open: boolean) => {
		if (open) {
			setHasSelection(Boolean(terminalRef.current?.hasSelection()));
		}
	};
	return {
		copyToClipboard,
		copySelection,
		pasteIntoTerminal,
		hasSelection,
		handleContextMenuOpenChange,
	};
}

export const WorkspaceTerminal: React.FC<WorkspaceTerminalProps> = ({
	ref,
	agentId,
	operatingSystem,
	className,
	autoFocus = true,
	canOpen = true,
	initialCommand,
	containerName,
	containerUser,
	onStatusChange,
	onExit,
	onError,
	onContentReady,
	reconnectionToken,
	sessionId,
	baseUrl,
	terminalFontFamily = DEFAULT_TERMINAL_FONT_FAMILY,
	terminalFontSize = DEFAULT_TERMINAL_FONT_SIZE,
	renderer,
	emulator,
	backgroundColor,
	onOpenLink,
	loading = false,
	errorMessage,
	testId,
}) => {
	const scopeId = useId();
	const terminalWrapperRef = useRef<HTMLDivElement>(null);
	const terminalRef = useRef<TerminalEmulator | undefined>(undefined);
	const websocketRef = useRef<Websocket | undefined>(undefined);
	const handleOpenLink = useEffectEvent((uri: string) => {
		if (onOpenLink) {
			onOpenLink(uri);
		} else {
			window.open(uri, "_blank", "noopener");
		}
	});
	const handleStatusChange = useEffectEvent((status: ConnectionStatus) => {
		onStatusChange?.(status);
	});
	const handleExit = useEffectEvent((exitCode: number | undefined) => {
		onExit?.(exitCode);
		onStatusChange?.("exited");
	});
	const handleContentReady = useEffectEvent(() => {
		onContentReady?.();
	});
	const [terminal, setTerminal] = useState<TerminalEmulator>();
	const {
		copyToClipboard,
		copySelection,
		pasteIntoTerminal,
		hasSelection,
		handleContextMenuOpenChange,
	} = useTerminalClipboard(terminalRef);

	const reportTerminalError = useEffectEvent((error: Error) => {
		console.error(error);
		onError?.(error);
	});
	const reportGhosttyFallback = useEffectEvent((error: unknown) => {
		console.error("Ghostty failed to start, falling back to xterm:", {
			client_session_id: sessionId,
			error,
		});
	});

	const getTerminalDimensions = useEffectEvent(
		(terminal: TerminalEmulator): { height: number; width: number } | null => {
			if (terminal.rows <= 0 || terminal.cols <= 0) {
				reportTerminalError(
					new Error(
						`Terminal has non-positive dimensions: ${terminal.rows}x${terminal.cols}`,
					),
				);
				return null;
			}

			return {
				height: terminal.rows,
				width: terminal.cols,
			};
		},
	);

	const refit = useCallback(() => {
		const terminal = terminalRef.current;
		if (!terminal) {
			return;
		}

		// Fitting a zero-size container clamps the terminal and PTY to the minimum column count.
		const mountNode = terminalWrapperRef.current;
		if (
			!mountNode ||
			mountNode.clientWidth === 0 ||
			mountNode.clientHeight === 0
		) {
			return;
		}

		try {
			terminal.fit();
		} catch {
			// Expected transient fit failure while the terminal initializes.
		}
	}, []);

	useImperativeHandle(
		ref,
		() => ({
			refit,
		}),
		[refit],
	);

	useEffect(() => {
		if (!canOpen) {
			return;
		}

		const mountNode = terminalWrapperRef.current;
		if (!mountNode) {
			reportTerminalError(new Error("Terminal mount container is unavailable"));
			return;
		}

		const emulatorOptions: TerminalEmulatorOptions = {
			fontFamily: terminalFontFamily,
			fontSize: terminalFontSize,
			backgroundColor,
			renderer,
			onKey: (event) => {
				// Make shift+enter send ^[^M (escaped carriage return). Applications
				// typically take this to mean to insert a literal newline.
				if (event.shiftKey && event.key === "Enter") {
					if (event.type === "keydown") {
						websocketRef.current?.send(
							encodeTerminalPayload({ data: ESCAPED_CARRIAGE_RETURN }),
						);
					}
					return false;
				}

				// Make ctrl+shift+c (command+shift+c on macOS) copy the selected text.
				// By default this usually launches the browser dev tools, but users
				// expect this keybinding to copy when in the context of the web terminal.
				if (
					isPrimaryModifierPressed(event) &&
					event.shiftKey &&
					event.key === "C"
				) {
					event.preventDefault();
					if (event.type === "keydown") {
						copySelection();
					}
					return false;
				}

				return true;
			},
			onOpenLink: (uri) => {
				handleOpenLink(uri);
			},
			onClipboardWrite: (text) => {
				void copyToClipboard(text);
			},
			// Browsers don't support automatic copy to the X11 primary
			// selection (highlighted text that can be pasted with
			// middle-click). Instead, copy-on-select writes to the
			// system clipboard. This means users can't middle-click
			// paste in the terminal after selecting, but this tradeoff
			// is necessary because web browsers don't expose primary
			// selection APIs. Most web terminal users expect Ctrl+V or
			// right-click paste anyway.
			onSelectionChange: copySelection,
		};

		const resizeObserver = new ResizeObserver(refit);
		resizeObserver.observe(mountNode);
		window.addEventListener("resize", refit);
		const detach = mountTerminal(emulator, mountNode, emulatorOptions, {
			onChange: (instance) => {
				terminalRef.current = instance;
				refit();
				setTerminal(instance);
			},
			onFallback: (error) => reportGhosttyFallback(error),
			onError: (error) => reportTerminalError(error),
		});
		return () => {
			window.removeEventListener("resize", refit);
			resizeObserver.disconnect();
			detach();
		};
	}, [
		canOpen,
		emulator,
		copyToClipboard,
		copySelection,
		refit,
		renderer,
		terminalFontFamily,
		terminalFontSize,
		backgroundColor,
	]);

	useEffect(() => {
		if (!terminal || !canOpen || !autoFocus || loading) {
			return;
		}

		const frame = requestAnimationFrame(() => {
			if (terminalRef.current === terminal) {
				terminal.focus();
			}
		});

		return () => {
			cancelAnimationFrame(frame);
		};
	}, [terminal, canOpen, autoFocus, loading]);

	// Notify after first output paints so consumers can hide connection latency.
	useEffect(() => {
		if (!terminal || terminalRef.current !== terminal) {
			return;
		}
		const painted = terminal.onFirstContentPainted(() => {
			handleContentReady();
		});
		return () => {
			painted.dispose();
		};
	}, [terminal]);

	useEffect(() => {
		// Settings can replace the emulator in this commit. State still points
		// to the disposed instance until the next render.
		if (!terminal || terminalRef.current !== terminal || !canOpen) {
			return;
		}

		terminal.clear();
		terminal.setInputEnabled(false);

		if (loading) {
			return;
		}

		if (errorMessage) {
			terminal.writeln(errorMessage);
			handleStatusChange("disconnected");
			return;
		}

		if (!agentId) {
			const error = new Error("Terminal requires agentId to connect");
			reportTerminalError(error);
			terminal.writeln(error.message);
			handleStatusChange("disconnected");
			return;
		}

		refit();
		// Fall back to standard dimensions if the terminal hasn't rendered
		// yet (e.g. fit() failed during renderer startup). The correct
		// size will be sent once the ResizeObserver fires.
		const initialDimensions = getTerminalDimensions(terminal) ?? {
			height: 24,
			width: 80,
		};

		let websocket: Websocket | null;
		const disposers = [
			terminal.onData((data) => {
				websocket?.send(encodeTerminalPayload({ data }));
			}),
			terminal.onResize((event) => {
				if (event.rows <= 0 || event.cols <= 0) {
					reportTerminalError(
						new Error(
							`Terminal received non-positive resize: ${event.rows}x${event.cols}`,
						),
					);
					return;
				}

				websocket?.send(
					encodeTerminalPayload({ height: event.rows, width: event.cols }),
				);
			}),
		];

		let disposed = false;
		const isDetached = () => disposed || terminalRef.current !== terminal;
		terminalWebsocketUrl(
			baseUrl,
			reconnectionToken,
			agentId,
			initialCommand,
			initialDimensions.height,
			initialDimensions.width,
			containerName,
			containerUser,
			sessionId,
		)
			.then((url) => {
				if (isDetached()) {
					return;
				}

				websocket = new WebsocketBuilder(url)
					.withBackoff(new ExponentialBackoff(1000, 6))
					.build();
				const scheduleTerminalResize = () => {
					window.setTimeout(() => {
						if (isDetached()) {
							return;
						}

						const dimensions = getTerminalDimensions(terminal);
						if (!dimensions) {
							return;
						}

						websocket?.send(
							encodeTerminalPayload({
								height: dimensions.height,
								width: dimensions.width,
							}),
						);
					}, 0);
				};
				websocket.binaryType = "arraybuffer";
				websocketRef.current = websocket;
				websocket.addEventListener(WebsocketEvent.open, () => {
					if (isDetached()) {
						return;
					}
					terminal.setInputEnabled(true);
					terminal.setWindowsMode?.(operatingSystem === "windows");
					refit();
					scheduleTerminalResize();
					handleStatusChange("connected");
				});
				websocket.addEventListener(WebsocketEvent.error, (_, event) => {
					if (isDetached()) {
						return;
					}
					console.error("WebSocket error:", {
						client_session_id: sessionId,
						event,
					});
					terminal.setInputEnabled(false);
					handleStatusChange("disconnected");
				});
				websocket.addEventListener(WebsocketEvent.close, (ws, event) => {
					if (isDetached()) {
						return;
					}
					terminal.setInputEnabled(false);
					if (event.code === PROCESS_EXITED_CLOSE_CODE) {
						// Closing from the client side stops websocket-ts from retrying.
						ws.close();
						const exitCode = Number.parseInt(event.reason, 10);
						handleExit(Number.isFinite(exitCode) ? exitCode : undefined);
						return;
					}
					handleStatusChange("disconnected");
				});
				websocket.addEventListener(WebsocketEvent.message, (_, event) => {
					if (isDetached()) {
						return;
					}
					terminal.write(new Uint8Array(event.data));
				});
				websocket.addEventListener(WebsocketEvent.reconnect, () => {
					if (isDetached() || !websocket) {
						return;
					}

					websocket.binaryType = "arraybuffer";
					refit();
					const dimensions = getTerminalDimensions(terminal);
					if (!dimensions) {
						return;
					}
					websocket.send(
						encodeTerminalPayload({
							height: dimensions.height,
							width: dimensions.width,
						}),
					);
				});
			})
			.catch((error) => {
				if (isDetached()) {
					return;
				}
				console.error("WebSocket connection failed:", {
					client_session_id: sessionId,
					error,
				});
				reportTerminalError(
					error instanceof Error ? error : new Error(String(error)),
				);
				handleStatusChange("disconnected");
			});

		return () => {
			disposed = true;
			for (const disposer of disposers) {
				disposer.dispose();
			}
			websocket?.close(1000);
			websocketRef.current = undefined;
		};
	}, [
		canOpen,
		agentId,
		baseUrl,
		containerName,
		containerUser,
		errorMessage,
		initialCommand,
		loading,
		operatingSystem,
		reconnectionToken,
		sessionId,
		refit,
		terminal,
	]);

	const terminalScopeSelector = `[data-terminal-scope="${scopeId}"]`;

	return (
		<>
			<style>{`
				${terminalScopeSelector} .xterm {
					padding: 4px;
					width: 100%;
					height: 100%;
				}

				${terminalScopeSelector} .xterm-viewport {
					/* This is required to force full-width on the terminal. */
					/* Otherwise there's a small white bar to the right of the scrollbar. */
					width: auto !important;
				}

				${terminalScopeSelector} .xterm-viewport::-webkit-scrollbar {
					width: 8px;
				}

				${terminalScopeSelector} .xterm-viewport::-webkit-scrollbar-track {
					background-color: transparent;
				}

				${terminalScopeSelector} .xterm-viewport::-webkit-scrollbar-thumb {
					min-height: 20px;
					background-color: hsl(var(--surface-scrollbar));
				}
			`}</style>
			<ContextMenu onOpenChange={handleContextMenuOpenChange}>
				<ContextMenuTrigger asChild disabled={isMac()}>
					<div
						className={cn(
							"workspace-terminal size-full flex-1 min-h-0 overflow-hidden bg-surface-tertiary",
							className,
						)}
						ref={terminalWrapperRef}
						data-terminal-scope={scopeId}
						data-testid={testId}
					/>
				</ContextMenuTrigger>
				<ContextMenuContent
					onCloseAutoFocus={(event) => {
						event.preventDefault();
						terminalRef.current?.focus();
					}}
				>
					<ContextMenuItem disabled={!hasSelection} onSelect={copySelection}>
						Copy
					</ContextMenuItem>
					<ContextMenuItem onSelect={() => void pasteIntoTerminal()}>
						Paste
					</ContextMenuItem>
				</ContextMenuContent>
			</ContextMenu>
		</>
	);
};
