/**
 * `exited` means the session's process ended on its own. Unlike
 * `disconnected`, the terminal does not reconnect.
 */
export type ConnectionStatus =
	| "connected"
	| "disconnected"
	| "exited"
	| "initializing";

/** Identifies the agent session that a terminal connects to. */
export type TerminalConnection = {
	agentId: string | undefined;
	operatingSystem?: string;
	reconnectionToken: string;
	/**
	 * The session ID correlates all logs, requests, and telemetry for this
	 * terminal session. Unlike the reconnection token, it is not persisted in
	 * the URL: a new page load (including a reload) is a new session.
	 */
	sessionId: string;
	baseUrl?: string;
	initialCommand?: string;
	containerName?: string;
	containerUser?: string;
};

/** Options for creating the xterm instance. Changing one recreates it. */
export type TerminalAppearance = {
	fontFamily?: string;
	fontSize?: number;
	renderer?: string;
};

/**
 * Callbacks are read when an event fires, so passing new functions does not
 * recreate the terminal or reconnect.
 */
export type TerminalEvents = {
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
	onOpenLink?: (uri: string) => void;
};
