import {
	type ParsedMessage,
	parseWebSocketMessage,
} from "./parseWebSocketMessage";

/** Connection events and incoming messages available to a one-way subscriber. */
export type WebSocketEventType = "close" | "error" | "message" | "open";

/** The original browser event with its decoded JSON value or parse error. */
export type OneWayMessageEvent<TData> = ParsedMessage<TData> & {
	readonly sourceEvent: MessageEvent<string>;
};

type OneWayEventPayloadMap<TData> = {
	close: CloseEvent;
	error: Event;
	message: OneWayMessageEvent<TData>;
	open: Event;
};

type WebSocketMessageCallback = (payload: MessageEvent<string>) => void;

type OneWayEventCallback<TData, TEvent extends WebSocketEventType> = (
	payload: OneWayEventPayloadMap<TData>[TEvent],
) => void;

/** A read-only JSON stream with removable listeners and explicit connection cleanup. */
export type OneWayWebSocketApi<TData> = {
	get url(): string;

	addEventListener: <TEvent extends WebSocketEventType>(
		eventType: TEvent,
		callback: OneWayEventCallback<TData, TEvent>,
	) => void;

	removeEventListener: <TEvent extends WebSocketEventType>(
		eventType: TEvent,
		callback: OneWayEventCallback<TData, TEvent>,
	) => void;

	close: (closeCode?: number, reason?: string) => void;
};

type BrowserWebSocketInit = Readonly<{
	apiRoute: string;
	serverProtocols?: string | string[];
	searchParams?: Record<string, string> | URLSearchParams;
	binaryType?: BinaryType;
	websocketInit?: (url: string, protocols?: string | string[]) => WebSocket;
	location?: Readonly<{
		protocol: string;
		host: string;
	}>;
}>;

function defaultInit(url: string, protocols?: string | string[]): WebSocket {
	return new WebSocket(url, protocols);
}

/** Open a WebSocket for an API route on the supplied host or the current page's host. */
export function openBrowserWebSocket({
	apiRoute,
	searchParams,
	serverProtocols,
	binaryType = "blob",
	location = window.location,
	websocketInit = defaultInit,
}: BrowserWebSocketInit): WebSocket {
	if (
		!apiRoute.startsWith("/api/v2/") &&
		!apiRoute.startsWith("/api/experimental")
	) {
		throw new Error(
			`API route '${apiRoute}' does not begin with '/api/v2/' or '/api/experimental'`,
		);
	}
	const protocol = location.protocol === "https:" ? "wss:" : "ws:";
	const query = (
		searchParams instanceof URLSearchParams
			? searchParams
			: new URLSearchParams(searchParams)
	).toString();
	const socket = websocketInit(
		`${protocol}//${location.host}${apiRoute}${query ? `?${query}` : ""}`,
		serverProtocols,
	);
	socket.binaryType = binaryType;
	return socket;
}

/** Receive JSON messages from a browser WebSocket without exposing a send method. */
export class OneWayWebSocket<TData = unknown>
	implements OneWayWebSocketApi<TData>
{
	readonly #socket: WebSocket;
	readonly #errorListeners = new Set<(e: Event) => void>();
	readonly #messageListenerWrappers = new Map<
		OneWayEventCallback<TData, "message">,
		WebSocketMessageCallback
	>();

	constructor(init: BrowserWebSocketInit | WebSocket) {
		this.#socket = "apiRoute" in init ? openBrowserWebSocket(init) : init;
	}

	get url(): string {
		return this.#socket.url;
	}

	addEventListener<TEvent extends WebSocketEventType>(
		event: TEvent,
		callback: OneWayEventCallback<TData, TEvent>,
	): void {
		if (this.#socket.readyState === WebSocket.CLOSED) {
			return;
		}

		// Not happy about all the type assertions, but there are some nasty
		// type contravariance issues if you try to resolve the function types
		// properly. This is actually the lesser of two evils
		const looseCallback = callback as OneWayEventCallback<
			TData,
			WebSocketEventType
		>;

		// WebSockets automatically handle de-duping callbacks, but we have to
		// do a separate check for the wrappers
		if (this.#messageListenerWrappers.has(looseCallback)) {
			return;
		}
		if (event !== "message") {
			this.#socket.addEventListener(event, looseCallback);
			if (event === "error") {
				this.#errorListeners.add(looseCallback);
			}
			return;
		}

		const wrapped = (event: MessageEvent<string>): void => {
			const messageCallback = looseCallback as OneWayEventCallback<
				TData,
				"message"
			>;

			messageCallback({
				sourceEvent: event,
				...parseWebSocketMessage<TData>(event.data),
			});
		};

		this.#socket.addEventListener(event as "message", wrapped);
		this.#messageListenerWrappers.set(looseCallback, wrapped);
	}

	removeEventListener<TEvent extends WebSocketEventType>(
		event: TEvent,
		callback: OneWayEventCallback<TData, TEvent>,
	): void {
		const looseCallback = callback as OneWayEventCallback<
			TData,
			WebSocketEventType
		>;

		if (event !== "message") {
			this.#socket.removeEventListener(event, looseCallback);
			if (event === "error") {
				this.#errorListeners.delete(looseCallback);
			}
			return;
		}
		if (!this.#messageListenerWrappers.has(looseCallback)) {
			return;
		}

		const wrapper = this.#messageListenerWrappers.get(looseCallback);
		if (wrapper === undefined) {
			throw new Error(
				`Cannot unregister callback for event ${event}. This is likely an issue with the browser itself.`,
			);
		}

		this.#socket.removeEventListener(event as "message", wrapper);
		this.#messageListenerWrappers.delete(looseCallback);
	}

	close(closeCode?: number, reason?: string): void {
		// Eject all error event listeners, mainly for ergonomics in React dev
		// mode. React's StrictMode will create additional connections to ensure
		// there aren't any render bugs, but manually closing a connection via a
		// cleanup function sometimes causes error events to get dispatched for
		// a connection that is no longer wired up to the UI
		for (const cb of this.#errorListeners) {
			this.#socket.removeEventListener("error", cb);
			this.#errorListeners.delete(cb);
		}

		this.#socket.close(closeCode, reason);
	}
}
