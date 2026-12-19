import {
	createWebSocketReconnectController,
	type ReconnectSchedule,
	type ReconnectSocket,
	type RetryPolicy,
} from "./webSocketReconnectController";

export type { ReconnectSchedule };

type ReconnectingWebSocketOptions<TSocket> = Omit<
	RetryPolicy,
	"onRetryScheduled"
> & {
	connect: () => TSocket;
	onOpen?: (socket: TSocket) => void;
	onDisconnect?: (schedule: ReconnectSchedule) => void;
};

/** Connect immediately, notify on each scheduled retry, and return a function to stop watching. */
export function createReconnectingWebSocket<TSocket extends ReconnectSocket>({
	onDisconnect,
	...options
}: ReconnectingWebSocketOptions<TSocket>): () => void {
	return createWebSocketReconnectController({
		...options,
		onRetryScheduled: onDisconnect,
	}).dispose;
}
