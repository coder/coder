/** The socket lifecycle required for retries, independent of how messages are decoded. */
export type ReconnectSocket = {
	addEventListener(
		event: "open" | "close" | "error",
		handler: (event: unknown) => void,
	): void;
	close(): void;
};

/** Timing of the next retry. Attempts start at one and reset on open or manual reconnect. */
export type ReconnectSchedule = {
	attempt: number;
	delayMs: number;
	retryingAt: string;
};

type ConnectionFailure =
	| { type: "factory"; error: unknown }
	| { type: "close" | "error"; event: unknown };

/** Decide which failures to retry and how long to wait between attempts. */
export type RetryPolicy = {
	/** Return false to pause. A rejected check retries the check, not the socket. */
	shouldRetry?: (
		failure: ConnectionFailure,
		signal: AbortSignal,
	) => boolean | Promise<boolean>;
	onRetryScheduled?: (schedule: ReconnectSchedule) => void;
	baseMs?: number;
	maxMs?: number;
	factor?: number;
	jitter?: number;
	/** Defaults to a hard cap. With beforeJitter the randomized delay can exceed maxMs. */
	cap?: "beforeJitter" | "afterJitter";
	random?: () => number;
};

type ReconnectOptions<TSocket extends ReconnectSocket> = RetryPolicy & {
	/** Hand over the socket before open. The factory owns errors until handoff. */
	connect: (signal: AbortSignal) => TSocket | Promise<TSocket>;
	/** Attach subscriptions before open, only for the latest successful factory. */
	onSocketCreated?: (socket: TSocket, signal: AbortSignal) => void;
	onOpen?: (socket: TSocket) => void;
};

const unitInterval = (value: number, fallback: number) =>
	Number.isFinite(value) ? Math.min(Math.max(value, 0), 1) : fallback;

function retryDelay(
	attempt: number,
	{
		baseMs = 1000,
		factor = 2,
		maxMs = 10000,
		jitter = 0.3,
		random = Math.random,
		cap,
	}: RetryPolicy,
) {
	const max = Number.isFinite(maxMs) ? Math.max(0, maxMs) : 0;
	const raw = baseMs * factor ** (attempt - 1);
	const base = Number.isFinite(raw) ? Math.min(Math.max(raw, 0), max) : max;
	const spread = unitInterval(jitter, 0);
	const offset =
		spread === 0 ? 0 : (unitInterval(random(), 0.5) * 2 - 1) * spread;
	const delay = Math.round(base * (1 + offset));
	return cap === "beforeJitter" ? delay : Math.min(delay, max);
}

/**
 * Connect immediately and retry failures with exponential backoff.
 * disconnect pauses retries, reconnect starts a fresh attempt, and dispose stops permanently.
 */
export function createWebSocketReconnectController<
	TSocket extends ReconnectSocket,
>(options: ReconnectOptions<TSocket>) {
	let active: TSocket | undefined;
	let operation: AbortController | undefined;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let attempt = 0;
	let disposed = false;

	// Abort and close can synchronously call dispose or reconnect. Publish the
	// replacement first so callbacks can cancel it without losing ownership.
	function replaceOperation(next?: AbortController) {
		const previous = operation;
		const socket = active;
		operation = next;
		active = undefined;
		clearTimeout(timer);
		previous?.abort();
		socket?.close();
	}

	function schedule(signal: AbortSignal, retry: () => void) {
		if (signal.aborted) return;
		const delayMs = retryDelay(++attempt, options);
		timer = setTimeout(retry, delayMs);
		options.onRetryScheduled?.({
			attempt,
			delayMs,
			retryingAt: new Date(Date.now() + delayMs).toISOString(),
		});
	}

	function failed(signal: AbortSignal, failure: ConnectionFailure) {
		if (signal.aborted) return;
		if (failure.type === "close") active = undefined;
		const check = new AbortController();
		replaceOperation(check);
		async function decide() {
			if (check.signal.aborted) return;
			try {
				if (
					options.shouldRetry &&
					!(await options.shouldRetry(failure, check.signal))
				)
					return;
			} catch {
				schedule(check.signal, decide);
				return;
			}
			schedule(check.signal, connect);
		}
		void decide();
	}

	async function connect() {
		if (disposed) return;
		const connection = new AbortController();
		const { signal } = connection;
		replaceOperation(connection);
		if (signal.aborted) return;
		let socket: TSocket;
		try {
			const result = options.connect(signal);
			// A synchronous factory must not yield before listeners are attached.
			socket = "then" in result ? await result : result;
		} catch (error) {
			failed(signal, { type: "factory", error });
			return;
		}
		// Node ws emits an error when closed during the handshake, even for a stale result.
		socket.addEventListener("error", (event) =>
			failed(signal, { type: "error", event }),
		);
		if (signal.aborted) {
			socket.close();
			return;
		}
		active = socket;
		socket.addEventListener("open", () => {
			if (!signal.aborted) {
				attempt = 0;
				options.onOpen?.(socket);
			}
		});
		socket.addEventListener("close", (event) =>
			failed(signal, { type: "close", event }),
		);
		options.onSocketCreated?.(socket, signal);
	}

	function disconnect() {
		attempt = 0;
		replaceOperation();
	}

	void connect();
	return {
		disconnect,
		reconnect() {
			attempt = 0;
			void connect();
		},
		dispose() {
			disposed = true;
			disconnect();
		},
	};
}
