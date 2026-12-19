import "@xterm/xterm/css/xterm.css";
import { CanvasAddon } from "@xterm/addon-canvas";
import { FitAddon } from "@xterm/addon-fit";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { Terminal } from "@xterm/xterm";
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
import type { ConnectionStatus } from "./types";

export type WorkspaceTerminalHandle = {
	refit: () => void;
};

type WorkspaceTerminalProps = {
	ref?: React.Ref<WorkspaceTerminalHandle>;
	agentId: string | undefined;
	operatingSystem?: string;
	className?: string;
	autoFocus?: boolean;
	isVisible?: boolean;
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
	/**
	 * Called when the running program sets the window title with an OSC 0 or
	 * OSC 2 escape sequence. An empty title asks to clear a previous one.
	 */
	onTitleChange?: (title: string) => void;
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

// fallow-ignore-next-line complexity -- the score adds a point per prop, so any new prop fails the gate until this component is split.
export const WorkspaceTerminal: React.FC<WorkspaceTerminalProps> = ({
	ref,
	agentId,
	operatingSystem,
	className,
	autoFocus = true,
	isVisible = true,
	initialCommand,
	containerName,
	containerUser,
	onStatusChange,
	onExit,
	onError,
	onContentReady,
	onTitleChange,
	reconnectionToken,
	sessionId,
	baseUrl,
	terminalFontFamily = DEFAULT_TERMINAL_FONT_FAMILY,
	terminalFontSize = DEFAULT_TERMINAL_FONT_SIZE,
	renderer,
	backgroundColor,
	onOpenLink,
	loading = false,
	errorMessage,
	testId,
}) => {
	const scopeId = useId();
	const terminalWrapperRef = useRef<HTMLDivElement>(null);
	const fitAddonRef = useRef<FitAddon | undefined>(undefined);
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
	const handleTitleChange = useEffectEvent((title: string) => {
		onTitleChange?.(title);
	});
	const [terminal, setTerminal] = useState<Terminal>();
	const { copyToClipboard, readFromClipboard } = useClipboard();

	const [hasSelection, setHasSelection] = useState(false);
	const handleContextMenuOpenChange = (open: boolean) => {
		if (open) {
			setHasSelection(Boolean(terminal?.hasSelection()));
		}
	};
	const copyTerminalSelection = () => {
		const selection = terminal?.getSelection();
		if (selection) {
			void copyToClipboard(selection);
		}
	};
	const pasteIntoTerminal = async () => {
		if (!terminal) {
			return;
		}
		try {
			const text = await readFromClipboard();
			if (text) {
				terminal.paste(text);
			}
		} catch (error) {
			toast.error("Failed to paste from clipboard");
			console.error(error);
		} finally {
			terminal.focus();
		}
	};

	const reportTerminalError = useEffectEvent((error: Error) => {
		console.error(error);
		onError?.(error);
	});

	const getTerminalDimensions = useEffectEvent(
		(terminal: Terminal): { height: number; width: number } | null => {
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
		const fitAddon = fitAddonRef.current;
		if (!fitAddon) {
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

		// We have to fit twice here. It's unknown why, but the
		// first fit will overflow slightly in some scenarios.
		// Applying a second fit resolves this.
		try {
			fitAddon.fit();
			fitAddon.fit();
		} catch {
			// Expected transient fit failure while xterm initializes.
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
		if (!isVisible) {
			return;
		}

		const mountNode = terminalWrapperRef.current;
		if (!mountNode) {
			reportTerminalError(new Error("Terminal mount container is unavailable"));
			return;
		}

		const nextTerminal = new Terminal({
			allowProposedApi: true,
			allowTransparency: true,
			// Use the selected terminal font for block element, box drawing,
			// quadrant, and powerline glyphs. xterm's custom glyph renderer helps
			// when fonts lack powerline glyphs, but it changes block and quadrant
			// shapes and breaks TUIs that use them for pixel art, like Claude
			// Code's logo.
			customGlyphs: false,
			disableStdin: false,
			fontFamily: terminalFontFamily,
			fontSize: terminalFontSize,
			...(backgroundColor ? { theme: { background: backgroundColor } } : {}),
		});

		if (renderer === "webgl") {
			nextTerminal.loadAddon(new WebglAddon());
		} else if (renderer === "canvas") {
			nextTerminal.loadAddon(new CanvasAddon());
		}

		const fitAddon = new FitAddon();
		fitAddonRef.current = fitAddon;
		nextTerminal.loadAddon(fitAddon);
		nextTerminal.loadAddon(new Unicode11Addon());
		nextTerminal.unicode.activeVersion = "11";
		nextTerminal.loadAddon(
			new WebLinksAddon((_, uri) => {
				handleOpenLink(uri);
			}),
		);

		// OSC 52 clipboard support. Programs like tmux send this escape
		// sequence to copy text to the host's system clipboard.
		nextTerminal.parser.registerOscHandler(52, (data) => {
			const separatorIndex = data.indexOf(";");
			if (separatorIndex === -1) {
				return false;
			}
			const payload = data.slice(separatorIndex + 1);
			// A "?" payload is a clipboard read query. Responding would
			// require writing back to the PTY, which is not supported.
			if (!payload || payload === "?") {
				return false;
			}
			try {
				const bytes = Uint8Array.from(atob(payload), (c) => c.charCodeAt(0));
				const decoded = new TextDecoder().decode(bytes);
				void copyToClipboard(decoded);
			} catch {
				// Invalid base64; ignore.
				return false;
			}
			return true;
		});

		const copySelection = () => {
			const selection = nextTerminal.getSelection();
			if (selection) {
				copyToClipboard(selection);
			}
		};

		// There is no way to remove this handler, so we must attach it once and
		// rely on a ref to send it to the current socket.
		nextTerminal.attachCustomKeyEventHandler((event) => {
			// Without a live session, let Tab move focus out of the terminal so
			// keyboard users can reach the notice's buttons.
			if (event.key === "Tab" && nextTerminal.options.disableStdin) {
				return false;
			}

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
		});

		// Browsers don't support automatic copy to the X11 primary
		// selection (highlighted text that can be pasted with
		// middle-click). Instead, copy-on-select writes to the
		// system clipboard. This means users can't middle-click
		// paste in the terminal after selecting, but this tradeoff
		// is necessary because web browsers don't expose primary
		// selection APIs. Most web terminal users expect Ctrl+V or
		// right-click paste anyway.
		nextTerminal.onSelectionChange(() => {
			copySelection();
		});

		nextTerminal.onTitleChange(handleTitleChange);

		nextTerminal.open(mountNode);
		refit();

		// The canvas and WebGL renderers keep reusing the fallback glyph drawn
		// before a lazily loaded font arrives, so rebuild their glyph cache.
		const redrawWithLoadedFonts = () => {
			nextTerminal.clearTextureAtlas();
		};
		document.fonts.addEventListener("loadingdone", redrawWithLoadedFonts);

		window.addEventListener("resize", refit);

		const resizeObserver = new ResizeObserver(() => {
			refit();
		});
		resizeObserver.observe(mountNode);

		// oxlint-disable-next-line react-you-might-not-need-an-effect/no-external-store-subscription -- This effect creates the xterm instance; setTerminal exposes it to the effects that drive it.
		setTerminal(nextTerminal);

		return () => {
			document.fonts.removeEventListener("loadingdone", redrawWithLoadedFonts);
			window.removeEventListener("resize", refit);
			resizeObserver.disconnect();
			fitAddonRef.current = undefined;
			setTerminal(undefined);
			// xterm queues its initial viewport synchronization in a timer.
			window.setTimeout(() => nextTerminal.dispose(), 0);
		};
	}, [
		isVisible,
		copyToClipboard,
		refit,
		renderer,
		terminalFontFamily,
		terminalFontSize,
		backgroundColor,
	]);

	useEffect(() => {
		if (!isVisible) {
			return;
		}

		refit();
	}, [isVisible, refit]);

	useEffect(() => {
		if (!terminal || !isVisible || !autoFocus || loading) {
			return;
		}

		const frame = requestAnimationFrame(() => {
			terminal.focus();
		});

		return () => {
			cancelAnimationFrame(frame);
		};
	}, [terminal, isVisible, autoFocus, loading]);

	// Notify after first output paints so consumers can hide connection latency.
	useEffect(() => {
		if (!terminal) {
			return;
		}
		let hasParsedOutput = false;
		const writeParsed = terminal.onWriteParsed(() => {
			hasParsedOutput = true;
		});
		// onWriteParsed fires before xterm paints; gate on the next onRender so
		// pixels are present before the terminal is revealed. clear()/refresh
		// fire onRender without a parse and are intentionally ignored.
		const rendered = terminal.onRender(() => {
			if (!hasParsedOutput) {
				return;
			}
			writeParsed.dispose();
			rendered.dispose();
			handleContentReady();
		});
		return () => {
			writeParsed.dispose();
			rendered.dispose();
		};
	}, [terminal]);

	useEffect(() => {
		if (!terminal || !isVisible) {
			return;
		}

		terminal.clear();
		terminal.options.disableStdin = true;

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
				if (disposed) {
					return;
				}

				websocket = new WebsocketBuilder(url)
					.withBackoff(new ExponentialBackoff(1000, 6))
					.build();
				const scheduleTerminalResize = () => {
					window.setTimeout(() => {
						if (disposed) {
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
					if (disposed) {
						return;
					}
					terminal.options = {
						disableStdin: false,
						windowsMode: operatingSystem === "windows",
					};
					refit();
					scheduleTerminalResize();
					handleStatusChange("connected");
				});
				websocket.addEventListener(WebsocketEvent.error, (_, event) => {
					if (disposed) {
						return;
					}
					console.error("WebSocket error:", {
						client_session_id: sessionId,
						event,
					});
					terminal.options.disableStdin = true;
					handleStatusChange("disconnected");
				});
				websocket.addEventListener(WebsocketEvent.close, (ws, event) => {
					if (disposed) {
						return;
					}
					terminal.options.disableStdin = true;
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
					if (disposed) {
						return;
					}
					terminal.write(new Uint8Array(event.data));
				});
				websocket.addEventListener(WebsocketEvent.reconnect, () => {
					if (disposed || !websocket) {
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
				if (disposed) {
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
		isVisible,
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
						terminal?.focus();
					}}
				>
					<ContextMenuItem
						disabled={!hasSelection}
						onSelect={copyTerminalSelection}
					>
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
