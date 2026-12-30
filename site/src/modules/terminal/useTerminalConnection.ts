import type { Terminal } from "@xterm/xterm";
import { useEffect, useEffectEvent } from "react";
import {
	ExponentialBackoff,
	type Websocket,
	WebsocketBuilder,
	WebsocketEvent,
} from "websocket-ts";
import { encodeTerminalPayload, terminalWebsocketUrl } from "#/utils/terminal";
import type {
	ConnectionStatus,
	TerminalConnection,
	TerminalEvents,
} from "./types";

// Matches workspacesdk.ReconnectingPTYExitedCloseCode. The close reason is the
// decimal exit code, or empty when it is unknown.
const PROCESS_EXITED_CLOSE_CODE = 4000;

type UseTerminalConnectionOptions = {
	terminal: Terminal | undefined;
	refit: () => void;
	websocketRef: React.RefObject<Websocket | undefined>;
	connection: TerminalConnection;
	events: TerminalEvents;
	isVisible: boolean;
	loading: boolean;
	errorMessage: string | undefined;
};

/**
 * Connects `terminal` to the agent's PTY over a reconnecting websocket and
 * reports the connection status. While `loading` it waits, and when
 * `errorMessage` is set it prints the message instead of connecting.
 */
export const useTerminalConnection = ({
	terminal,
	refit,
	websocketRef,
	connection,
	events,
	isVisible,
	loading,
	errorMessage,
}: UseTerminalConnectionOptions) => {
	const {
		agentId,
		operatingSystem,
		reconnectionToken,
		sessionId,
		baseUrl,
		initialCommand,
		containerName,
		containerUser,
	} = connection;
	const handleStatusChange = useEffectEvent((status: ConnectionStatus) => {
		events.onStatusChange?.(status);
	});
	const handleExit = useEffectEvent((exitCode: number | undefined) => {
		events.onExit?.(exitCode);
		events.onStatusChange?.("exited");
	});
	const reportTerminalError = useEffectEvent((error: Error) => {
		console.error(error);
		events.onError?.(error);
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
		websocketRef,
	]);
};
