/** The socket lifecycle required for retries, independent of how messages are decoded. */
export type ReconnectSocket = {
	addEventListener(
		event: "open" | "close" | "error",
		handler: (event: unknown) => void,
	): void;
	close(): void;
};

/** Async factories must handle socket errors, including cancellation, until handoff. */
export type SocketResult = ReconnectSocket | Promise<ReconnectSocket>;

/** Timing of the next retry. Attempts start at one and reset after a stable connection or manual reconnect. */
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
	/** How long a connection must stay open to reset the backoff. Defaults to 10 seconds. */
	stableMs?: number;
	random?: () => number;
};

/** Retrying includes checking whether the stream is still needed after a drop. */
type ConnectionState =
	| "connecting"
	| "open"
	| "retrying"
	| "disconnected"
	| "disposed";

/** A subscription can resume after a pause, but not after completion or disposal. */
export type Subscription = {
	readonly state: ConnectionState;
	disconnect(): void;
	reconnect(): void;
	dispose(): void;
};

/** Each subscription owns its retry policy and reports transitions, starting with connecting. */
export type SubscriptionOptions = {
	retryPolicy?: RetryPolicy;
	onStateChange?: (state: ConnectionState, failure?: ConnectionFailure) => void;
};

type ReconnectOptions<TSocket extends ReconnectSocket> = RetryPolicy & {
	onStateChange?: SubscriptionOptions["onStateChange"];
	/**
	 * Hand over the socket before open, or resolve to null if recovery finished without one.
	 * fail reconnects an open socket whose server reported an error.
	 */
	connect: (
		signal: AbortSignal,
		fail: (error: unknown) => void,
	) => TSocket | Promise<TSocket | null>;
	onOpen?: (socket: TSocket) => void;
};

const unitInterval = (value: number, fallback: number) =>
	Number.isFinite(value) ? Math.min(Math.max(value, 0), 1) : fallback;

/** Exponential backoff with jitter for a one-based attempt number. */
export function retryDelay(
	attempt: number,
	{
		baseMs = 1000,
		factor = 2,
		maxMs = 10000,
		jitter = 0.3,
		random = Math.random,
		cap,
	}: RetryPolicy = {},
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

// Observer failures must not interrupt recovery or expose transport payloads.
async function notify(name: string, callback: () => unknown) {
	try {
		await callback();
	} catch {
		console.error(`WebSocket ${name} callback failed`);
	}
}

/**
 * Connect immediately and retry failures with exponential backoff.
 * disconnect pauses retries, reconnect starts a fresh attempt, and dispose stops permanently.
 */
export function createWebSocketReconnectController<
	TSocket extends ReconnectSocket,
>(options: ReconnectOptions<TSocket>): Subscription {
	let activeSocket: TSocket | undefined;
	let currentOperation: AbortController | undefined;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let attempt = 0;
	let state: ConnectionState = "disconnected";

	function setState(next: ConnectionState, failure?: ConnectionFailure) {
		if (state === next || state === "disposed") return;
		state = next;
		void notify("onStateChange", () => options.onStateChange?.(state, failure));
	}

	// Abort and close can synchronously call dispose or reconnect. Publish the
	// replacement first so callbacks can cancel it without losing ownership.
	function replaceOperation(next?: AbortController) {
		const previous = currentOperation;
		const socket = activeSocket;
		currentOperation = next;
		activeSocket = undefined;
		clearTimeout(timer);
		previous?.abort();
		socket?.close();
	}

	function scheduleRetry(signal: AbortSignal, retry: () => void) {
		if (signal.aborted) return;
		const delayMs = retryDelay(++attempt, options);
		if (signal.aborted) return;
		timer = setTimeout(retry, delayMs);
		void notify("onRetryScheduled", () =>
			options.onRetryScheduled?.({
				attempt,
				delayMs,
				retryingAt: new Date(Date.now() + delayMs).toISOString(),
			}),
		);
	}

	async function evaluateRetry(
		signal: AbortSignal,
		failure: ConnectionFailure,
	) {
		if (signal.aborted) return;
		let retry: boolean;
		try {
			retry = options.shouldRetry
				? await options.shouldRetry(failure, signal)
				: true;
		} catch {
			scheduleRetry(signal, () => evaluateRetry(signal, failure));
			return;
		}
		if (signal.aborted) return;
		if (retry) scheduleRetry(signal, connect);
		else setState("disconnected");
	}

	function handleFailure(signal: AbortSignal, failure: ConnectionFailure) {
		if (signal.aborted) return;
		if (failure.type === "close") activeSocket = undefined;
		const check = new AbortController();
		replaceOperation(check);
		if (check.signal.aborted) return;
		setState("retrying", failure);
		void evaluateRetry(check.signal, failure);
	}

	async function connect() {
		if (state === "disposed") return;
		const connection = new AbortController();
		const { signal } = connection;
		replaceOperation(connection);
		if (signal.aborted) return;
		setState("connecting");
		if (signal.aborted) return;
		let socket: TSocket | null;
		try {
			const result = options.connect(signal, (event) => {
				handleFailure(signal, { type: "error", event });
			});
			// A synchronous factory must not yield before listeners are attached.
			socket = "then" in result ? await result : result;
		} catch (error) {
			handleFailure(signal, { type: "factory", error });
			return;
		}
		if (socket === null) {
			if (!signal.aborted) setState("disconnected");
			return;
		}
		// Node ws emits an error when closed during the handshake, even for a stale result.
		socket.addEventListener("error", (event) =>
			handleFailure(signal, { type: "error", event }),
		);
		if (signal.aborted) {
			socket.close();
			return;
		}
		activeSocket = socket;
		socket.addEventListener("open", () => {
			if (signal.aborted) return;
			// Only a connection that stays open resets the backoff, so a server that
			// accepts and then fails is still retried with growing delays.
			timer = setTimeout(() => {
				attempt = 0;
			}, options.stableMs ?? 10_000);
			setState("open");
			if (!signal.aborted)
				void notify("onOpen", () => options.onOpen?.(socket));
		});
		socket.addEventListener("close", (event) =>
			handleFailure(signal, { type: "close", event }),
		);
	}

	function disconnect() {
		attempt = 0;
		replaceOperation();
		if (!currentOperation) setState("disconnected");
	}

	void connect();
	return {
		get state() {
			return state;
		},
		disconnect,
		reconnect() {
			attempt = 0;
			void connect();
		},
		dispose() {
			if (state === "disposed") return;
			state = "disposed";
			replaceOperation();
			void notify("onStateChange", () => options.onStateChange?.(state));
		},
	};
}
