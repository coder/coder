import type { ParsedMessage } from "../utils/oneWayMessages";
import {
	createWebSocketReconnectController,
	type ReconnectSocket,
	type RetryPolicy,
} from "../utils/webSocketReconnectController";
import type {
	ServerSentEvent,
	WorkspaceAgentListContainersResponse,
} from "./typesGenerated";
import type { WatchOptions } from "./webSocketApi";

type SnapshotSource<T> =
	| {
			/** Pass the options directly to a WebSocketApi watch, before any async handoff. */
			subscribe: (
				options: Required<WatchOptions<T>>,
			) => ReconnectSocket | Promise<ReconnectSocket>;
			connect?: never;
	  }
	| {
			/** A synchronous one-way socket can be subscribed to in the same turn. */
			connect: (signal: AbortSignal) => ReconnectSocket & {
				subscribe(listener: (frame: ParsedMessage<T>) => void): () => void;
			};
			subscribe?: never;
	  };

type SnapshotWatchOptions<T> = SnapshotSource<T> & {
	onSnapshot: (value: T) => void;
	onParseError: (error: Error) => void;
	onServerError?: (error: unknown) => void;
	retryPolicy?: RetryPolicy;
};

/**
 * Reconnect to a snapshot stream, ignoring pings and reporting errors separately.
 * Workspace and metadata snapshots retain their event envelopes. Container snapshots do not use envelopes.
 */
export function watchSnapshots<
	T extends ServerSentEvent | WorkspaceAgentListContainersResponse,
>(watch: SnapshotWatchOptions<T>) {
	function deliver(message: ParsedMessage<T>) {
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
	}

	return createWebSocketReconnectController({
		...watch.retryPolicy,
		connect(signal) {
			const onMessage = (frame: ParsedMessage<T>) => {
				if (!signal.aborted) deliver(frame);
			};
			if (watch.subscribe) return watch.subscribe({ signal, onMessage });
			const socket = watch.connect(signal);
			const unsubscribe = socket.subscribe(onMessage);
			signal.addEventListener("abort", unsubscribe, { once: true });
			return socket;
		},
	});
}
