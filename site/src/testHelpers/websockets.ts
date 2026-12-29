import { type Mock, onTestFinished } from "vitest";
import * as browserStreamsModule from "#/api/browserStreams";
import type { WebSocketTransport } from "#/api/webSocketApi";
import * as browser from "#/utils/browserWebSocket";
import {
	OneWayWebSocket,
	type WebSocketEventType,
} from "#/utils/OneWayWebSocket";

type SocketSendData = Parameters<WebSocket["send"]>[0];

export type MockWebSocketServer = Readonly<{
	url: URL;
	publishMessage: (event: MessageEvent<string>) => void;
	publishJson: (data: unknown) => void;
	publishError: (event: Event) => void;
	publishClose: (event: CloseEvent) => void;
	publishOpen: (event: Event) => void;

	readonly isConnectionOpen: boolean;
	readonly clientSentData: readonly SocketSendData[];
}>;

type CallbackStore = {
	[K in keyof WebSocketEventMap]: Set<(event: WebSocketEventMap[K]) => void>;
};

export type MockWebSocket = Omit<WebSocket, "send"> & {
	/**
	 * A version of the WebSocket `send` method that has been pre-wrapped inside
	 * a vitest mock.
	 *
	 * The vitest mock functionality should be used at a minimum. Basically:
	 * 1. If you want to check that the mock socket sent something to the mock
	 *    server: call the `send` method as a function, and then check the
	 *    `clientSentData` on `MockWebSocketServer` to see what data got
	 *    received.
	 * 2. If you need to make sure that the client-side `send` method got called
	 *    at all: you can use the vitest mock functionality, but you should
	 *    probably also be checking `clientSentData` still and making additional
	 *    assertions with it.
	 *
	 * Generally, tests should center around whether socket-to-server
	 * communication was successful, not whether the client-side method was
	 * called.
	 */
	send: Mock<(data: SocketSendData) => void>;
};

export function createMockWebSocket(
	url: string,
	protocol?: string | string[] | undefined,
): readonly [MockWebSocket, MockWebSocketServer] {
	if (!url.startsWith("ws://") && !url.startsWith("wss://")) {
		throw new Error("URL must start with ws:// or wss://");
	}

	const activeProtocol = Array.isArray(protocol)
		? protocol.join(" ")
		: (protocol ?? "");

	let isOpen = true;
	let readyStateValue: 0 | 1 | 2 | 3 = 0; // CONNECTING
	const store: CallbackStore = {
		message: new Set(),
		error: new Set(),
		close: new Set(),
		open: new Set(),
	};

	const sentData: SocketSendData[] = [];

	const mockSocket: MockWebSocket = {
		CONNECTING: 0,
		OPEN: 1,
		CLOSING: 2,
		CLOSED: 3,

		url,
		protocol: activeProtocol,
		get readyState() {
			return readyStateValue;
		},
		binaryType: "blob",
		bufferedAmount: 0,
		extensions: "",
		onclose: null,
		onerror: null,
		onmessage: null,
		onopen: null,
		dispatchEvent: vi.fn(),

		send: vi.fn((data) => {
			if (!isOpen) {
				return;
			}
			sentData.push(data);
		}),

		addEventListener: <E extends WebSocketEventType>(
			eventType: E,
			callback: (event: WebSocketEventMap[E]) => void,
		) => {
			if (!isOpen) {
				return;
			}
			const subscribers = store[eventType];
			subscribers.add(callback);
		},

		removeEventListener: <E extends WebSocketEventType>(
			eventType: E,
			callback: (event: WebSocketEventMap[E]) => void,
		) => {
			if (!isOpen) {
				return;
			}
			const subscribers = store[eventType];
			subscribers.delete(callback);
		},

		close: () => {
			isOpen = false;
		},
	};

	const publisher: MockWebSocketServer = {
		url: new URL(url),
		get isConnectionOpen() {
			return isOpen;
		},

		get clientSentData() {
			return [...sentData];
		},

		publishOpen: (event) => {
			if (!isOpen) {
				return;
			}
			readyStateValue = 1; // OPEN
			for (const sub of store.open) {
				sub(event);
			}
		},

		publishError: (event) => {
			if (!isOpen) {
				return;
			}
			for (const sub of store.error) {
				sub(event);
			}
		},

		publishJson: (data) =>
			publisher.publishMessage(
				new MessageEvent("message", { data: JSON.stringify(data) }),
			),
		publishMessage: (event) => {
			if (!isOpen) {
				return;
			}
			for (const sub of store.message) {
				sub(event);
			}
		},

		publishClose: (event) => {
			if (!isOpen) {
				return;
			}
			for (const sub of store.close) {
				sub(event);
			}
		},
	};

	return [mockSocket, publisher] as const;
}

/** Expose each connection for tests that send frames across retries. */
export function mockTransport() {
	const servers: MockWebSocketServer[] = [];
	const open = vi.fn<WebSocketTransport>(({ apiRoute, onText }) => {
		const [socket, server] = createMockWebSocket(
			`wss://example.test${apiRoute}`,
		);
		servers.push(server);
		socket.addEventListener("message", (event: MessageEvent<string>) =>
			onText(event.data),
		);
		return socket;
	});
	return { open, servers };
}

/** Pair the real one-way message parser with a controllable server. */
export function createMockOneWayWebSocket<T>() {
	const [socket, server] = createMockWebSocket("ws://test");
	return [new OneWayWebSocket<T>(socket), server] as const;
}

/**
 * Capture app sockets and drive them synchronously, unlike MSW's
 * mockWebSocketServer, so reconnect tests can step through fake-timer backoff.
 */
export function mockBrowserStreams() {
	const servers: MockWebSocketServer[] = [];
	const open = browser.openBrowserWebSocket;
	const spy = vi
		.spyOn(browser, "openBrowserWebSocket")
		.mockImplementation((request) =>
			open({
				...request,
				websocketInit(url, protocols) {
					const [socket, server] = createMockWebSocket(url, protocols);
					servers.push(server);
					return socket;
				},
			}),
		);
	onTestFinished(() => spy.mockRestore());
	return servers;
}

export function mockDynamicParameterWebSocket(): readonly [
	MockWebSocket,
	MockWebSocketServer,
] {
	const [mockWebSocket, mockPublisher] = createMockWebSocket("ws://test");
	vi.spyOn(
		browserStreamsModule,
		"templateVersionDynamicParameters",
	).mockImplementation((_versionId, _ownerId, callbacks) => {
		mockWebSocket.addEventListener("open", () => {
			callbacks.onOpen?.();
		});
		mockWebSocket.addEventListener("message", (event) => {
			callbacks.onMessage(JSON.parse(event.data));
		});
		mockWebSocket.addEventListener("error", () => {
			callbacks.onError(new Error("Connection for dynamic parameters failed."));
		});
		mockWebSocket.addEventListener("close", () => {
			callbacks.onClose();
		});
		return mockWebSocket;
	});
	return [mockWebSocket, mockPublisher];
}
