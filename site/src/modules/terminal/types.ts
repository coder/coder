/**
 * `exited` means the session's process ended on its own. Unlike
 * `disconnected`, the terminal does not reconnect.
 */
export type ConnectionStatus =
	| "connected"
	| "disconnected"
	| "exited"
	| "initializing";
