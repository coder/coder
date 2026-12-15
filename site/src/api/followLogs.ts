import { isAxiosError } from "axios";
import {
	createWebSocketReconnectController,
	type ReconnectSocket,
	type RetryPolicy,
} from "../utils/webSocketReconnectController";

type FollowLogsOptions<T> = {
	initialAfter: number;
	connect: (
		after: number,
		onBatch: (batch: readonly T[]) => void,
		signal: AbortSignal,
	) => ReconnectSocket | Promise<ReconnectSocket>;
	isActive: (signal: AbortSignal) => Promise<boolean>;
	fetchFinalLogs: (signal: AbortSignal) => Promise<readonly T[]>;
	onLogs: (logs: T[]) => void;
	onError: (error: unknown) => void;
	retryPolicy?: RetryPolicy;
	/** Classify transport setup and REST failures in the client's HTTP stack. */
	isPermanentError?: (error: unknown) => boolean;
};

function isPermanentHttpError(error: unknown) {
	const status = isAxiosError(error) ? error.response?.status : undefined;
	return status !== undefined && [400, 401, 403, 404, 410].includes(status);
}

/**
 * Resume build or agent logs after the highest ID seen and emit each new ID once.
 * The final read can fill earlier gaps, so callers control display order.
 */
export function followLogs<T extends { id: number }>(
	stream: FollowLogsOptions<T>,
) {
	const {
		initialAfter,
		retryPolicy,
		isPermanentError = isPermanentHttpError,
	} = stream;
	let after = initialAfter;
	let finished = false;
	const seen = new Set<number>();

	function receive(batch: readonly T[]) {
		const fresh = batch.filter(({ id }) => {
			if (id <= initialAfter || seen.has(id)) return false;
			seen.add(id);
			after = Math.max(after, id);
			return true;
		});
		if (fresh.length > 0) stream.onLogs(fresh);
	}

	const controller = createWebSocketReconnectController({
		...retryPolicy,
		connect(signal) {
			return stream.connect(
				after,
				(batch) => {
					if (!signal.aborted) receive(batch);
				},
				signal,
			);
		},
		async shouldRetry(failure, signal) {
			if (failure.type === "factory" && isPermanentError(failure.error)) {
				stream.onError(failure.error);
				return false;
			}
			// coderd can send the same normal close for shutdown and completion.
			// Once complete, retry only the final read, never the subscription.
			let final: readonly T[];
			try {
				if (!finished && (await stream.isActive(signal))) {
					if (signal.aborted) return false;
					return retryPolicy?.shouldRetry?.(failure, signal) ?? true;
				}
				if (signal.aborted) return false;
				finished = true;
				final = await stream.fetchFinalLogs(signal);
			} catch (error) {
				if (signal.aborted) return false;
				if (!isPermanentError(error)) throw error;
				stream.onError(error);
				return false;
			}
			if (!signal.aborted) receive(final);
			return false;
		},
	});

	return {
		...controller,
		reconnect() {
			if (!finished) controller.reconnect();
		},
	};
}
