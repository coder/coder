/** The decoded JSON value of a WebSocket frame or the error that prevented decoding. */
export type ParsedMessage<T> = Readonly<
	| { parsedMessage: T; parseError: undefined }
	| { parsedMessage: undefined; parseError: Error }
>;

function parseWebSocketMessage<T>(text: unknown): ParsedMessage<T> {
	if (typeof text !== "string") {
		return {
			parsedMessage: undefined,
			parseError: new Error("Expected a text frame"),
		};
	}
	try {
		return { parsedMessage: JSON.parse(text), parseError: undefined };
	} catch (error) {
		return {
			parsedMessage: undefined,
			parseError:
				error instanceof Error ? error : new Error("Invalid JSON frame"),
		};
	}
}

/** A decoded frame paired with the transport event that supplied it. */
export type OneWayMessage<T, Source> = ParsedMessage<T> & {
	readonly sourceEvent: Source;
};

type Listener<T, Source> = (message: OneWayMessage<T, Source>) => void;

/**
 * Decode a one-way JSON stream. Register listeners before starting the transport,
 * then pass each incoming frame to receive. Aborting stops delivery immediately.
 */
export class OneWayMessages<T, Source = void> {
	readonly #listeners = new Set<Listener<T, Source>>();

	constructor(private readonly signal?: AbortSignal) {}

	/** Register a listener once, even if the same callback is added again. */
	add(listener: Listener<T, Source>) {
		this.#listeners.add(listener);
	}

	/** Stop delivering frames to this listener without closing the stream. */
	remove(listener: Listener<T, Source>) {
		this.#listeners.delete(listener);
	}

	/** Decode each frame once, retaining the original event when supplied. */
	receive = (text: unknown, sourceEvent: Source) => {
		if (this.signal?.aborted || this.#listeners.size === 0) return;
		const message = { ...parseWebSocketMessage<T>(text), sourceEvent };
		// Snapshot the listeners so new callbacks wait until the next frame.
		// One failing consumer must not block the remaining subscribers.
		const listeners = [...this.#listeners];
		if (listeners.length === 1) return listeners[0](message);
		const errors: unknown[] = [];
		for (const listener of listeners) {
			if (this.signal?.aborted || !this.#listeners.has(listener)) continue;
			try {
				listener(message);
			} catch (error) {
				errors.push(error);
			}
		}
		if (errors.length === 1) throw errors[0];
		if (errors.length > 1)
			throw new AggregateError(errors, "WebSocket listeners failed");
	};
}
