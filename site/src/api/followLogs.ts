import {
	createWebSocketReconnectController,
	type SocketResult,
	type Subscription,
	type SubscriptionOptions,
} from "../utils/webSocketReconnectController";
import { isRecord } from "./streamValidation";

/** Callbacks and cursor for following a log source. */
export type FollowLogsOptions<T> = SubscriptionOptions & {
	/** Deliver only entries with a higher ID than this one. */
	after?: number;
	/** Whether the source can still produce logs. False ends the stream. */
	isActive: (id: string, signal: AbortSignal) => Promise<boolean>;
	/** Read entries after the given ID once the source finishes, to fill what the stream missed. */
	fetchFinalLogs: (
		id: string,
		after: number,
		signal: AbortSignal,
	) => Promise<readonly T[]>;
	/** New entries, each once. A final read can fill earlier gaps, so callers own the order. */
	onLogs: (logs: T[]) => void;
	/** A rejected frame (stream continues) or a permanent request failure (stream stops). */
	onError: (error: unknown) => void;
	/** The source finished. No further logs will arrive. */
	onDone?: () => void;
};

type LogStream<T> = {
	id: string;
	initialAfter: number;
	isLog: (value: unknown) => value is T;
	connect: (
		signal: AbortSignal,
		after: number,
		onBatch: (logs: unknown) => void,
	) => SocketResult;
};

function isPermanentHttpError(error: unknown) {
	if (!isRecord(error) || !isRecord(error.response)) return false;
	const { status } = error.response;
	return (
		typeof status === "number" && [400, 401, 403, 404, 410].includes(status)
	);
}

/**
 * Resume after the highest ID until the source finishes. coderd closes
 * normally on both completion and shutdown, so each close checks isActive.
 */
export function followLogs<T extends { id: number }>(
	options: FollowLogsOptions<T>,
	stream: LogStream<T>,
): Subscription {
	const { id, initialAfter, connect, isLog } = stream;
	const { isActive, fetchFinalLogs, retryPolicy, onLogs, onDone, onError } =
		options;
	let lastSeenId = initialAfter;
	let done = false;
	const seen = new Set<number>();

	function appendUnseenLogs(batch: unknown) {
		// Validate the whole batch before committing any IDs to the resume cursor.
		if (!Array.isArray(batch) || !batch.every(isLog)) {
			onError(new Error("Received invalid log entries."));
			return;
		}
		const fresh = batch.filter(({ id }) => {
			if (id <= initialAfter || seen.has(id)) return false;
			seen.add(id);
			lastSeenId = Math.max(lastSeenId, id);
			return true;
		});
		if (fresh.length) onLogs(fresh);
	}

	// Both reads are idempotent, so a transient failure retries the whole check.
	async function shouldResume(signal: AbortSignal) {
		const active = await isActive(id, signal);
		if (active) return true;
		if (signal.aborted) return false;
		const logs = await fetchFinalLogs(id, lastSeenId, signal);
		if (signal.aborted) return false;
		appendUnseenLogs(logs);
		done = true;
		onDone?.();
		return false;
	}

	const controller = createWebSocketReconnectController({
		...retryPolicy,
		onStateChange: options.onStateChange,
		connect: (signal) => connect(signal, lastSeenId, appendUnseenLogs),
		async shouldRetry(failure, signal) {
			if (failure.type === "factory" && isPermanentHttpError(failure.error)) {
				onError(failure.error);
				return false;
			}
			let resume: boolean;
			try {
				resume = await shouldResume(signal);
			} catch (error) {
				if (signal.aborted || !isPermanentHttpError(error)) throw error;
				onError(error);
				return false;
			}
			if (!resume) return false;
			return retryPolicy?.shouldRetry?.(failure, signal) ?? true;
		},
	});
	return {
		get state() {
			return controller.state;
		},
		disconnect: controller.disconnect,
		dispose: controller.dispose,
		reconnect() {
			if (!done) controller.reconnect();
		},
	};
}
