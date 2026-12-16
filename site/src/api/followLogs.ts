import {
	createWebSocketReconnectController,
	type SocketResult,
	type Subscription,
	type SubscriptionOptions,
} from "../utils/webSocketReconnectController";
import { isRecord } from "./streamValidation";

/** Resource-specific reads used to distinguish server shutdown from log completion. */
export type LogRecovery<T> = {
	isActive: (id: string, signal: AbortSignal) => Promise<boolean>;
	fetchFinalLogs: (id: string, signal: AbortSignal) => Promise<readonly T[]>;
	isPermanentError?: (error: unknown) => boolean;
};

/** Follow entries strictly after the supplied ID. Completion includes the final read. */
export type FollowLogsOptions<T> = SubscriptionOptions & {
	after?: number;
	onLogs: (logs: T[]) => void;
	onError: (error: unknown) => void;
	onDone?: () => void;
};

type LogStream<T> = {
	id: string;
	recovery: LogRecovery<T>;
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

/** Resume at the highest accepted ID. Final reads may fill earlier gaps, so callers own display order. */
export function followLogs<T extends { id: number }>(
	options: FollowLogsOptions<T>,
	stream: LogStream<T>,
): Subscription {
	const { id, recovery, initialAfter, connect, isLog } = stream;
	const { isPermanentError = isPermanentHttpError } = recovery;
	const { retryPolicy, onStateChange, onLogs, onDone, onError } = options;
	let lastSeenId = initialAfter;
	let phase: "streaming" | "reconciling" | "completed" = "streaming";
	const seen = new Set<number>();

	function appendUnseenLogs(batch: unknown) {
		// Validate the whole batch before committing any IDs to the resume cursor.
		if (!Array.isArray(batch) || !batch.every(isLog)) {
			onError(new Error("Invalid log payload"));
			return false;
		}
		const fresh = batch.filter(({ id }) => {
			if (id <= initialAfter || seen.has(id)) return false;
			seen.add(id);
			lastSeenId = Math.max(lastSeenId, id);
			return true;
		});
		if (fresh.length) onLogs(fresh);
		return true;
	}

	async function reconcileFinalLogs(signal: AbortSignal) {
		const logs = await recovery.fetchFinalLogs(id, signal);
		if (signal.aborted) return null;
		if (!appendUnseenLogs(logs)) throw new Error("Invalid final logs");
		if (!signal.aborted) {
			phase = "completed";
			onDone?.();
		}
		return null;
	}

	// coderd can close normally on either shutdown or completion. A transient
	// read failure retries this decision, resuming at the last confirmed phase.
	async function shouldResumeStream(signal: AbortSignal) {
		try {
			if (phase === "streaming") {
				const active = await recovery.isActive(id, signal);
				if (signal.aborted) return false;
				if (active) return true;
				phase = "reconciling";
			}
			if (phase === "reconciling") await reconcileFinalLogs(signal);
		} catch (error) {
			if (signal.aborted) return false;
			if (!isPermanentError(error)) throw error;
			onError(error);
		}
		return false;
	}

	const controller = createWebSocketReconnectController({
		...retryPolicy,
		onStateChange,
		// A manual reconnect after a pause must resume any unfinished final read.
		connect: (signal) =>
			phase === "reconciling"
				? reconcileFinalLogs(signal)
				: connect(signal, lastSeenId, appendUnseenLogs),
		async shouldRetry(failure, signal) {
			if (failure.type === "factory") {
				if (isPermanentError(failure.error)) {
					onError(failure.error);
					return false;
				}
				if (phase === "reconciling") return true;
			}
			if (!(await shouldResumeStream(signal)) || signal.aborted) return false;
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
			if (phase !== "completed") controller.reconnect();
		},
	};
}
