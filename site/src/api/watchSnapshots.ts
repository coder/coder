import type { ParsedMessage } from "../utils/oneWayMessages";
import {
	createWebSocketReconnectController,
	type ReconnectSocket,
	type SocketResult,
	type SubscriptionOptions,
} from "../utils/webSocketReconnectController";
import type {
	ServerSentEvent,
	WorkspaceAgentListContainersResponse,
} from "./typesGenerated";
import type { OpenOptions } from "./webSocketApi";

/** Snapshot streams carry server events or bare container lists. */
export type SnapshotFrame =
	| ServerSentEvent
	| WorkspaceAgentListContainersResponse;

type SnapshotSource<T> =
	| {
			/** Pass these options to the open method before any async handoff. */
			subscribe: (options: Required<OpenOptions<T>>) => SocketResult;
			connect?: never;
	  }
	| {
			/** A synchronous one-way socket can be subscribed to in the same turn. */
			connect: (signal: AbortSignal) => ReconnectSocket & {
				subscribe(listener: (frame: ParsedMessage<T>) => void): () => void;
			};
			subscribe?: never;
	  };

type SnapshotWatchOptions<T> = SnapshotSource<T> &
	SubscriptionOptions & {
		onSnapshot: (value: T) => void;
		onParseError: (error: Error) => void;
		onServerError?: (error: unknown) => void;
	};

/**
 * Reconnect to a snapshot stream, ignoring pings and reporting errors separately.
 * Workspace and metadata snapshots retain their event envelopes. Container snapshots do not use envelopes.
 */
export function watchSnapshots<T extends SnapshotFrame>(
	watch: SnapshotWatchOptions<T>,
) {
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
		onStateChange: watch.onStateChange,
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
