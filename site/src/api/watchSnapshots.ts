import {
	type ParsedMessage,
	parseWebSocketMessage,
} from "../utils/parseWebSocketMessage";
import {
	createWebSocketReconnectController,
	type ReconnectSocket,
	type RetryPolicy,
} from "../utils/webSocketReconnectController";
import type {
	ServerSentEvent,
	WorkspaceAgentListContainersResponse,
} from "./typesGenerated";

type SnapshotSocket<T> = ReconnectSocket & {
	addEventListener(
		event: "message",
		handler: (frame: ParsedMessage<T> | { data: unknown }) => void,
	): void;
};

type SnapshotWatchOptions<T> = {
	connect: (
		signal: AbortSignal,
	) => SnapshotSocket<T> | Promise<SnapshotSocket<T>>;
	onSnapshot: (value: T) => void;
	onParseError: (error: Error) => void;
	onServerError?: (error: unknown) => void;
	retryPolicy?: RetryPolicy;
};

/** Workspace and metadata streams send event envelopes. Containers send bare snapshots. */
export function watchSnapshots<
	T extends ServerSentEvent | WorkspaceAgentListContainersResponse,
>(watch: SnapshotWatchOptions<T>) {
	return createWebSocketReconnectController({
		...watch.retryPolicy,
		connect: watch.connect,
		onSocketCreated(socket, signal) {
			socket.addEventListener("message", (frame) => {
				if (signal.aborted) return;
				const message =
					"data" in frame ? parseWebSocketMessage<T>(frame.data) : frame;
				if (message.parseError) {
					watch.onParseError(message.parseError);
					return;
				}
				const snapshot = message.parsedMessage;
				if (!snapshot || typeof snapshot !== "object") {
					watch.onParseError(new Error("Expected a snapshot object"));
					return;
				}
				if ("type" in snapshot) {
					if (snapshot.type === "error") watch.onServerError?.(snapshot.data);
					if (snapshot.type !== "data") return;
				}
				watch.onSnapshot(snapshot);
			});
		},
	});
}
