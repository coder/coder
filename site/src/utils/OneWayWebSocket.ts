import { type OneWayMessage, OneWayMessages } from "./oneWayMessages";

/** Connection events and incoming messages available to a one-way subscriber. */
export type WebSocketEventType = "close" | "error" | "message" | "open";

/** The original browser event with its decoded JSON value or parse error. */
export type OneWayMessageEvent<TData> = OneWayMessage<
	TData,
	MessageEvent<string>
>;

type OneWayEventPayloadMap<TData> = {
	close: CloseEvent;
	error: Event;
	message: OneWayMessageEvent<TData>;
	open: Event;
};

type OneWayEventCallback<TData, TEvent extends WebSocketEventType> = (
	payload: OneWayEventPayloadMap<TData>[TEvent],
) => void;

type ListenerArgs<T> = {
	[K in WebSocketEventType]: [event: K, callback: OneWayEventCallback<T, K>];
}[WebSocketEventType];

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
	readonly #messages = new OneWayMessages<TData, MessageEvent<string>>();

	constructor(init: BrowserWebSocketInit | WebSocket) {
		this.#socket = "apiRoute" in init ? openBrowserWebSocket(init) : init;
		this.#socket.addEventListener("message", (event: MessageEvent<string>) => {
			this.#messages.receive(event.data, event);
		});
	}

	get url(): string {
		return this.#socket.url;
	}

	/** Subscribe to decoded messages without handling browser lifecycle events. */
	subscribe(listener: (message: OneWayMessageEvent<TData>) => void) {
		this.addEventListener("message", listener);
		return () => this.removeEventListener("message", listener);
	}

	addEventListener<TEvent extends WebSocketEventType>(
		event: TEvent,
		callback: OneWayEventCallback<TData, TEvent>,
	): void;
	addEventListener(...[event, callback]: ListenerArgs<TData>) {
		if (this.#socket.readyState === WebSocket.CLOSED) return;
		if (event === "message") {
			this.#messages.add(callback);
		} else if (event === "close") {
			this.#socket.addEventListener(event, callback);
		} else {
			if (event === "error") this.#errorListeners.add(callback);
			this.#socket.addEventListener(event, callback);
		}
	}

	removeEventListener<TEvent extends WebSocketEventType>(
		event: TEvent,
		callback: OneWayEventCallback<TData, TEvent>,
	): void;
	removeEventListener(...[event, callback]: ListenerArgs<TData>) {
		if (event === "message") {
			this.#messages.remove(callback);
		} else if (event === "close") {
			this.#socket.removeEventListener(event, callback);
		} else {
			if (event === "error") this.#errorListeners.delete(callback);
			this.#socket.removeEventListener(event, callback);
		}
	}

	close(closeCode?: number, reason?: string): void {
		// Closing during the browser handshake can emit an error after unmount.
		for (const cb of this.#errorListeners) {
			this.#socket.removeEventListener("error", cb);
			this.#errorListeners.delete(cb);
		}
		this.#socket.close(closeCode, reason);
	}
}
