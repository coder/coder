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

it("lets a client pause retries based on the server close event", async () => {
	const [socket, server] = createMockWebSocket("ws://watch");
	const connect = vi.fn(() => socket);
	const close = new CloseEvent("close", { code: 1002 });
	const shouldRetry = vi.fn(() => false);
	const controller = createWebSocketReconnectController({
		connect,
		shouldRetry,
	});
	server.publishClose(close);
	await vi.runAllTimersAsync();
	expect(shouldRetry).toHaveBeenCalledExactlyOnceWith(
		{ type: "close", event: close },
		expect.any(AbortSignal),
	);
	expect(connect).toHaveBeenCalledOnce();
	expect(controller.state).toBe("disconnected");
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

it("backs off rejected factories with the extension's pre-jitter cap", async () => {
	const [socket] = createMockWebSocket("ws://stream");
	const connect = vi
		.fn(async () => socket)
		.mockRejectedValueOnce(new Error("unavailable"));
	const controller = createWebSocketReconnectController({
		connect,
		baseMs: 250,
		maxMs: 250,
		jitter: 0.1,
		random: () => 1,
		cap: "beforeJitter",
	});
	await vi.advanceTimersByTimeAsync(274);
	expect(connect).toHaveBeenCalledTimes(1);
	await vi.advanceTimersByTimeAsync(1);
	expect(connect).toHaveBeenCalledTimes(2);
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

it("retries a rejected check before reconnecting and cancels check backoff on pause", async () => {
	const [first, server] = createMockWebSocket("ws://first");
	const [second, next] = createMockWebSocket("ws://next");
	const connect = vi.fn(() => second).mockReturnValueOnce(first);
	const shouldRetry = vi
		.fn<() => Promise<boolean>>()
		.mockRejectedValueOnce(new Error("offline"))
		.mockResolvedValueOnce(true)
		.mockRejectedValue(new Error("offline"));
	const controller = createWebSocketReconnectController({
		connect,
		shouldRetry,
		jitter: 0,
	});
	server.publishClose(new CloseEvent("close"));
	await vi.advanceTimersByTimeAsync(999);
	expect(shouldRetry).toHaveBeenCalledOnce();
	await vi.advanceTimersByTimeAsync(1);
	expect(shouldRetry).toHaveBeenCalledTimes(2);
	expect(connect).toHaveBeenCalledOnce();
	await vi.advanceTimersByTimeAsync(2000);
	expect(connect).toHaveBeenCalledTimes(2);
	next.publishClose(new CloseEvent("close"));
	await vi.advanceTimersByTimeAsync(0);
	controller.disconnect();
	await vi.runOnlyPendingTimersAsync();
	expect(shouldRetry).toHaveBeenCalledTimes(3);
});

it("keeps recovering when observers throw without logging their payloads", async ({
	onTestFinished,
}) => {
	const report = vi.spyOn(console, "error").mockImplementation(() => {});
	onTestFinished(() => report.mockRestore());
	const fail = () => {
		throw new Error("private payload");
	};
	const [socket, server] = createMockWebSocket("ws://watch");
	const controller = createWebSocketReconnectController({
		connect: vi.fn(() => socket).mockImplementationOnce(fail),
		onStateChange: fail,
		onRetryScheduled: async () => fail(),
		onOpen: fail,
	});
	await vi.runOnlyPendingTimersAsync();
	server.publishOpen(new Event("open"));
	expect(controller.state).toBe("open");
	controller.dispose();
	for (const observer of ["onStateChange", "onRetryScheduled", "onOpen"]) {
		expect(report).toHaveBeenCalledWith(expect.stringContaining(observer));
	}
	expect(report.mock.calls.flat().join(" ")).not.toContain("private payload");
});

it("keeps a nested reconnect and skips onOpen if the open observer pauses it", () => {
	const [first] = createMockWebSocket("ws://first");
	const [second, server] = createMockWebSocket("ws://second");
	const connect = vi
		.fn((_: AbortSignal) => second)
		.mockImplementationOnce((signal) => {
			signal.addEventListener("abort", () => controller.reconnect());
			return first;
		});
	const onOpen = vi.fn();
	const controller = createWebSocketReconnectController({
		connect,
		onOpen,
		onStateChange(state) {
			if (state === "open") controller.disconnect();
		},
	});
	controller.disconnect();
	expect(controller.state).toBe("connecting");
	server.publishOpen(new Event("open"));
	expect(controller.state).toBe("disconnected");
	expect(server.isConnectionOpen).toBe(false);
	expect(onOpen).not.toHaveBeenCalled();
});

it("does not schedule a retry if disconnected while sampling jitter", async () => {
	const [socket, server] = createMockWebSocket("ws://watch");
	const connect = vi.fn(() => socket);
	const onRetryScheduled = vi.fn();
	const controller = createWebSocketReconnectController({
		connect,
		onRetryScheduled,
		random() {
			controller.disconnect();
			return 0.5;
		},
	});
	server.publishClose(new CloseEvent("close"));
	await vi.runOnlyPendingTimersAsync();
	expect(connect).toHaveBeenCalledOnce();
	expect(onRetryScheduled).not.toHaveBeenCalled();
});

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
	expect(controller.state).toBe("disconnected");
	controller.reconnect();
	expect(controller.state).toBe("connecting");
	expect(connect).toHaveBeenCalledTimes(2);
	controller.dispose();
	controller.reconnect();
	expect(controller.state).toBe("disposed");
	expect(connect).toHaveBeenCalledTimes(2);
});
