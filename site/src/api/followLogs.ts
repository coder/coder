import {
	createWebSocketReconnectController,
	type SocketResult,
	type Subscription,
	type SubscriptionOptions,
} from "../utils/webSocketReconnectController";

/** Callbacks shared by build and agent subscriptions, regardless of the socket frame format. */
export type LogSubscriptionOptions<T> = SubscriptionOptions & {
	onLogs: (logs: T[]) => void;
	onError: (error: unknown) => void;
	/** Called only after the final read succeeds, not on a socket close. */
	onDone?: () => void;
};

type FollowLogsOptions<T> = LogSubscriptionOptions<T> & {
	initialAfter: number;
	connect: (
		after: number,
		onBatch: (batch: readonly T[]) => void,
		signal: AbortSignal,
	) => SocketResult;
	isActive: (signal: AbortSignal) => Promise<boolean>;
	fetchFinalLogs: (signal: AbortSignal) => Promise<readonly T[]>;
	/** Classify transport setup and REST failures in the client's HTTP stack. */
	isPermanentError?: (error: unknown) => boolean;
};

function isPermanentHttpError(error: unknown) {
	if (!error || typeof error !== "object" || !("response" in error))
		return false;
	const { response } = error;
	return (
		typeof response === "object" &&
		response !== null &&
		"status" in response &&
		typeof response.status === "number" &&
		[400, 401, 403, 404, 410].includes(response.status)
	);
}

/**
 * Resume build or agent logs after the highest ID seen and emit each new ID once.
 * The final read can fill earlier gaps, so callers control display order.
 */
export function followLogs<T extends { id: number }>(
	stream: FollowLogsOptions<T>,
): Subscription {
	const {
		initialAfter,
		retryPolicy,
		isPermanentError = isPermanentHttpError,
	} = stream;
	let after = initialAfter;
	let phase: "following" | "final" | "done" = "following";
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

	// A pause can interrupt the final read or its backoff. Resume that work,
	// never a socket for a resource we already know has finished.
	async function readFinal(signal: AbortSignal) {
		const final = await stream.fetchFinalLogs(signal);
		if (signal.aborted) return null;
		phase = "done";
		receive(final);
		if (!signal.aborted) stream.onDone?.();
		return null;
	}

	function retryFinalRead(error: unknown, signal: AbortSignal) {
		if (signal.aborted || phase === "done") return false;
		if (!isPermanentError(error)) return true;
		stream.onError(error);
		return false;
	}

	async function checkActivity(signal: AbortSignal) {
		try {
			return await stream.isActive(signal);
		} catch (error) {
			// A transient status failure retries this decision, not the socket.
			if (!isPermanentError(error)) throw error;
			if (!signal.aborted) stream.onError(error);
			return undefined;
		}
	}

	const controller = createWebSocketReconnectController({
		...retryPolicy,
		onStateChange: stream.onStateChange,
		connect(signal) {
			if (phase === "final") return readFinal(signal);
			return stream.connect(
				after,
				(batch) => {
					if (!signal.aborted) receive(batch);
				},
				signal,
			);
		},
		async shouldRetry(failure, signal) {
			if (phase !== "following" && failure.type === "factory") {
				return retryFinalRead(failure.error, signal);
			}
			if (failure.type === "factory" && isPermanentError(failure.error)) {
				stream.onError(failure.error);
				return false;
			}
			// coderd sends the same normal close for shutdown and completion.
			const active = await checkActivity(signal);
			if (signal.aborted || active === undefined) return false;
			if (active) return retryPolicy?.shouldRetry?.(failure, signal) ?? true;
			phase = "final";
			try {
				await readFinal(signal);
			} catch (error) {
				return retryFinalRead(error, signal);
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
