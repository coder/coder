import {
	createWebSocketReconnectController,
	type SocketResult,
	type Subscription,
	type SubscriptionOptions,
} from "../utils/webSocketReconnectController";
import { isRecord } from "./workspaceSnapshots";

/** Resource-specific reads used to distinguish server shutdown from log completion. */
export type LogReader<T> = {
	isActive: (id: string, signal: AbortSignal) => Promise<boolean>;
	fetchFinalLogs: (id: string, signal: AbortSignal) => Promise<readonly T[]>;
	isPermanentError?: (error: unknown) => boolean;
};

/** Follow entries strictly after the supplied ID. Completion includes the final read. */
export type LogSubscriptionOptions<T> = SubscriptionOptions & {
	after?: number;
	onLogs: (logs: T[]) => void;
	onError: (error: unknown) => void;
	onDone?: () => void;
};

function isPermanentHttpError(error: unknown) {
	if (!isRecord(error) || !isRecord(error.response)) return false;
	const { status } = error.response;
	return (
		typeof status === "number" && [400, 401, 403, 404, 410].includes(status)
	);
}

/** Resume at the highest accepted ID. Final reads may fill earlier gaps, so callers own display order. */
export function followLogs<T extends { id: number }>(
	options: LogSubscriptionOptions<T>,
	stream: {
		id: string;
		reader?: LogReader<T>;
		initialAfter: number;
		connect: (
			signal: AbortSignal,
			after: number,
			receive: (logs: T[]) => void,
		) => SocketResult;
	},
): Subscription {
	const { id, reader, initialAfter, connect } = stream;
	if (!reader)
		throw new Error("Configure a log recovery reader before following logs");
	const { isPermanentError = isPermanentHttpError } = reader;
	const { retryPolicy, onStateChange, onLogs, onDone, onError } = options;
	let after = initialAfter;
	let phase: "following" | "final" | "done" = "following";
	const seen = new Set<number>();

	function receive(batch: readonly T[]) {
		if (
			!Array.isArray(batch) ||
			!batch.every((log: T) => Number.isSafeInteger(log?.id))
		) {
			onError(new Error("Invalid log payload"));
			return false;
		}
		const fresh = batch.filter(({ id }) => {
			if (id <= initialAfter || seen.has(id)) return false;
			seen.add(id);
			after = Math.max(after, id);
			return true;
		});
		if (fresh.length) onLogs(fresh);
		return true;
	}

	// A pause during the final read or its backoff must not reopen the socket.
	const readFinal = async (signal: AbortSignal) => {
		const logs = await reader.fetchFinalLogs(id, signal);
		if (signal.aborted) return null;
		if (!receive(logs)) throw new Error("Invalid final logs");
		if (!signal.aborted) {
			phase = "done";
			onDone?.();
		}
		return null;
	};

	function retryRead(error: unknown, signal: AbortSignal) {
		if (signal.aborted || phase === "done") return false;
		if (isPermanentError(error)) {
			onError(error);
			return false;
		}
		// Reject to retry the status check. Only a confirmed terminal status switches to final reads.
		if (phase === "following") throw error;
		return true;
	}

	const controller = createWebSocketReconnectController({
		...retryPolicy,
		onStateChange,
		connect: (signal) =>
			phase === "final" ? readFinal(signal) : connect(signal, after, receive),
		async shouldRetry(failure, signal) {
			if (failure.type === "factory" && isPermanentError(failure.error)) {
				onError(failure.error);
				return false;
			}
			if (phase !== "following") return phase === "final";
			try {
				// coderd can close normally for either shutdown or completion.
				const active = await reader.isActive(id, signal);
				if (signal.aborted) return false;
				if (active) return retryPolicy?.shouldRetry?.(failure, signal) ?? true;
				phase = "final";
				await readFinal(signal);
			} catch (error) {
				return retryRead(error, signal);
			}
			return false;
		},
	});
	return {
		get state() {
			return controller.state;
		},
		disconnect: controller.disconnect,
		dispose: controller.dispose,
		reconnect() {
			if (phase !== "done") controller.reconnect();
		},
	};
}
