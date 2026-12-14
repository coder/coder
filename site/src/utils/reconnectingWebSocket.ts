import {
	createWebSocketReconnectController,
	type ReconnectSchedule,
	type ReconnectSocket,
	type RetryPolicy,
} from "./webSocketReconnectController";

export type { ReconnectSchedule };

type BrowserWatch<TSocket> = Omit<RetryPolicy, "onRetryScheduled"> & {
	connect: () => TSocket;
	onOpen?: (socket: TSocket) => void;
	onDisconnect?: (schedule: ReconnectSchedule) => void;
};

/** Preserve the dashboard's retry notification and React effect cleanup contract. */
export function createReconnectingWebSocket<TSocket extends ReconnectSocket>({
	onDisconnect,
	...options
}: BrowserWatch<TSocket>): () => void {
	return createWebSocketReconnectController({
		...options,
		onRetryScheduled: onDisconnect,
	}).dispose;
}
