import { onTestFinished } from "vitest";
import { createReconnectingWebSocket } from "./reconnectingWebSocket";

// Allow late events even after close, as happens with a queued browser error/close pair.
class TestSocket extends EventTarget {
	close = vi.fn();
}

function setup() {
	const sockets: TestSocket[] = [];
	const connect = () => {
		const socket = new TestSocket();
		sockets.push(socket);
		return socket;
	};
	return { connect, sockets, onDisconnect: vi.fn(), onOpen: vi.fn() };
}

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	vi.useRealTimers();
});

it.each([
	["default backoff", {}, 0.5, [1000, 2000, 4000, 8000, 10000]],
	["lower jitter bound", {}, 0, [700, 1400, 2800, 5600, 7000]],
	["upper jitter bound", { maxMs: 5000 }, 1, [1300, 2600, 5000, 5000]],
	["disabled jitter", { jitter: 0 }, 1, [1000]],
	["excess jitter", { jitter: 1.5 }, 1, [2000]],
	["negative jitter", { jitter: -0.5 }, 0, [1000]],
	["invalid jitter", { jitter: Number.NaN }, 1, [1000]],
	["invalid random sample", {}, Number.NaN, [1000]],
	["overflow", { factor: 1e308, maxMs: 5000 }, 0.5, [1000, 5000]],
] as const)(
	"announces and observes the retry delay for %s",
	(_scenario, options, random, delays) => {
		const { connect, sockets, onDisconnect } = setup();
		onTestFinished(
			createReconnectingWebSocket({
				connect,
				onDisconnect,
				random: () => random,
				...options,
			}),
		);
		for (const [index, delayMs] of delays.entries()) {
			const retryingAt = new Date(Date.now() + delayMs).toISOString();
			sockets[index].dispatchEvent(new CloseEvent("close"));
			expect(onDisconnect).toHaveBeenNthCalledWith(index + 1, {
				attempt: index + 1,
				delayMs,
				retryingAt,
			});
			vi.advanceTimersByTime(delayMs - 1);
			expect(sockets).toHaveLength(index + 1);
			vi.advanceTimersByTime(1);
			expect(sockets).toHaveLength(index + 2);
		}
	},
);

it("schedules one retry per failure, resets after a stable connection and cancels a pending retry on disposal", () => {
	const { connect, sockets, onDisconnect, onOpen } = setup();
	const dispose = createReconnectingWebSocket({
		connect,
		onDisconnect,
		onOpen,
		jitter: 0,
	});
	const [first] = sockets;
	first.dispatchEvent(new Event("error"));
	first.dispatchEvent(new CloseEvent("close"));
	expect(onDisconnect).toHaveBeenCalledOnce();
	vi.advanceTimersByTime(1000);
	const second = sockets[1];
	second.dispatchEvent(new Event("open"));
	expect(onOpen).toHaveBeenCalledExactlyOnceWith(second);
	vi.advanceTimersByTime(10_000);
	second.dispatchEvent(new CloseEvent("close"));
	expect(onDisconnect).toHaveBeenLastCalledWith(
		expect.objectContaining({ attempt: 1, delayMs: 1000 }),
	);
	dispose();
	vi.runAllTimers();
	expect(sockets).toHaveLength(2);
});

it("closes the active socket once and ignores late events after disposal", () => {
	const socket = new TestSocket();
	const connect = vi.fn(() => socket);
	const dispose = createReconnectingWebSocket({ connect });
	dispose();
	dispose();
	expect(socket.close).toHaveBeenCalledOnce();
	socket.dispatchEvent(new CloseEvent("close"));
	vi.runAllTimers();
	expect(connect).toHaveBeenCalledOnce();
});
