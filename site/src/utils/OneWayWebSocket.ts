import {
	type BrowserWebSocketInit,
	openBrowserWebSocket,
} from "./browserWebSocket";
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
export type OneWayWebSocketApi<TData> = Pick<
	OneWayWebSocket<TData>,
	"url" | "addEventListener" | "removeEventListener" | "close"
>;

/** Receive JSON messages from a browser WebSocket without exposing a send method. */
export class OneWayWebSocket<TData = unknown> {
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
