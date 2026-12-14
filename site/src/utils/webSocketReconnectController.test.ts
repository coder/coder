import { EventEmitter } from "node:events";
import { createDeferred } from "#/testHelpers/deferred";
import { createMockWebSocket } from "#/testHelpers/websockets";
import { createWebSocketReconnectController } from "./webSocketReconnectController";

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	vi.useRealTimers();
});

it("retries server shutdown but lets an adapter pause on protocol failures", async () => {
	let pair: ReturnType<typeof createMockWebSocket> | undefined;
	const connect = vi.fn(async () => {
		pair = createMockWebSocket("ws://watch");
		return pair[0];
	});
	const controller = createWebSocketReconnectController({
		connect,
		shouldRetry: (failure) =>
			failure.type !== "close" ||
			!(failure.event instanceof CloseEvent) ||
			![1002, 1003].includes(failure.event.code),
	});
	for (const code of [1000, 1001, 1006, 1002, 1003]) {
		const count = connect.mock.calls.length;
		await Promise.resolve();
		assert.isDefined(pair);
		pair[1].publishOpen(new Event("open"));
		pair[1].publishClose(new CloseEvent("close", { code }));
		await vi.runOnlyPendingTimersAsync();
		if (code === 1002 || code === 1003) {
			expect(connect).toHaveBeenCalledTimes(count);
			controller.reconnect();
		}
		expect(connect).toHaveBeenCalledTimes(count + 1);
	}
	controller.dispose();
});

it("handles errors closing a late Node socket without replacing the current connection", async () => {
	const events = new EventEmitter();
	const late = {
		addEventListener: events.on.bind(events),
		close: vi.fn(() => events.emit("error", new Error("closed before open"))),
	};
	const [current, server] = createMockWebSocket("ws://current");
	const pending = createDeferred<typeof late>();
	const onOpen = vi.fn();
	const controller = createWebSocketReconnectController({
		connect: vi
			.fn<() => WebSocket | Promise<typeof late>>(() => current)
			.mockImplementationOnce(() => pending.promise),
		onOpen,
	});
	controller.reconnect();
	server.publishOpen(new Event("open"));
	pending.resolve(late);
	await pending.promise;
	expect(late.close).toHaveReturnedWith(true);
	expect(onOpen).toHaveBeenCalledExactlyOnceWith(current);
	controller.disconnect();
	expect(server.isConnectionOpen).toBe(false);
});

it("backs off rejected factories with the extension's pre-jitter cap and preserves the first frame", async () => {
	const [socket, server] = createMockWebSocket("ws://stream");
	const receive = vi.fn();
	const connect = vi
		.fn(async () => socket)
		.mockRejectedValueOnce(new Error("unavailable"));
	const controller = createWebSocketReconnectController({
		connect,
		onSocketCreated: (socket) => socket.addEventListener("message", receive),
		baseMs: 250,
		maxMs: 250,
		jitter: 0.1,
		random: () => 1,
		cap: "beforeJitter",
	});
	await vi.advanceTimersByTimeAsync(274);
	expect(connect).toHaveBeenCalledTimes(1);
	await vi.advanceTimersByTimeAsync(1);
	server.publishOpen(new Event("open"));
	server.publishMessage(new MessageEvent("message", { data: "first" }));
	expect(receive).toHaveBeenCalledOnce();
	controller.dispose();
});

it.each(["close", "reconnect"])(
	"honors disposal during synchronous abort on %s",
	async (action) => {
		const [socket, server] = createMockWebSocket("ws://watch");
		const connect = vi.fn((signal: AbortSignal) => {
			signal.addEventListener("abort", () => controller.dispose());
			return socket;
		});
		const controller = createWebSocketReconnectController({ connect });
		if (action === "close") server.publishClose(new CloseEvent("close"));
		else controller.reconnect();
		await vi.runOnlyPendingTimersAsync();
		expect(connect).toHaveBeenCalledOnce();
	},
);

it("does not resume a paused or disposed subscription when a retry decision resolves", async () => {
	const [socket, server] = createMockWebSocket("ws://watch");
	const decision = createDeferred<boolean>();
	const connect = vi.fn(() => socket);
	const controller = createWebSocketReconnectController({
		connect,
		shouldRetry: () => decision.promise,
	});
	server.publishClose(new CloseEvent("close"));
	controller.disconnect();
	decision.resolve(true);
	await vi.runAllTimersAsync();
	expect(connect).toHaveBeenCalledTimes(1);
	controller.reconnect();
	expect(connect).toHaveBeenCalledTimes(2);
	controller.dispose();
	controller.reconnect();
	expect(connect).toHaveBeenCalledTimes(2);
});
