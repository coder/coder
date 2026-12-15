import { createDeferred } from "#/testHelpers/deferred";
import { MockWorkspaceBuildLogs, mockAxiosError } from "#/testHelpers/entities";
import { createMockWebSocket } from "#/testHelpers/websockets";
import { followLogs } from "./followLogs";

let dispose: (() => void) | undefined;

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	dispose?.();
	dispose = undefined;
	vi.useRealTimers();
});

const [first, second, third] = MockWorkspaceBuildLogs;
const forbidden = mockAxiosError({ status: 403 });

function setup() {
	const isActive = vi.fn(async () => true);
	const fetchFinalLogs = vi.fn(async () => [first, second, third]);
	const onError = vi.fn();
	const onDone = vi.fn();
	const received: typeof MockWorkspaceBuildLogs = [];
	const connections: {
		after: number;
		send: (logs: typeof received) => void;
		close: () => void;
	}[] = [];
	const connect = vi.fn(
		async (after: number, send: (logs: typeof received) => void) => {
			const [socket, server] = createMockWebSocket("ws://logs");
			connections.push({
				after,
				send,
				close: () =>
					server.publishClose(new CloseEvent("close", { code: 1000 })),
			});
			return socket;
		},
	);
	async function start() {
		const subscription = followLogs<typeof first>({
			initialAfter: first.id,
			connect,
			isActive,
			fetchFinalLogs,
			onError,
			onDone,
			onLogs: (logs) => received.push(...logs),
		});
		dispose = subscription.dispose;
		await vi.advanceTimersByTimeAsync(0);
		return subscription;
	}
	return {
		start,
		connect,
		isActive,
		fetchFinalLogs,
		onError,
		onDone,
		received,
		connections,
	};
}

it("retries only the final read and excludes history before the initial cursor", async () => {
	const { start, isActive, fetchFinalLogs, received, connections } = setup();
	isActive.mockResolvedValue(false);
	fetchFinalLogs.mockRejectedValueOnce(mockAxiosError({ status: 502 }));
	const { reconnect } = await start();
	connections[0].send([second]);
	connections[0].close();
	await vi.advanceTimersByTimeAsync(5000);
	expect(received).toEqual([second, third]);
	reconnect();
	expect(isActive).toHaveBeenCalledOnce();
	expect(connections).toHaveLength(1);
});

it.each(["in flight", "in backoff"])(
	"resumes only the final read when paused %s",
	async (phase) => {
		const { start, isActive, fetchFinalLogs, received, connections, onDone } =
			setup();
		isActive.mockResolvedValue(false);
		const pending = createDeferred<typeof MockWorkspaceBuildLogs>();
		if (phase === "in flight")
			fetchFinalLogs.mockReturnValueOnce(pending.promise);
		else fetchFinalLogs.mockRejectedValueOnce(mockAxiosError({ status: 502 }));
		const watch = await start();
		connections[0].send([second]);
		connections[0].close();
		await vi.advanceTimersByTimeAsync(0);
		expect(fetchFinalLogs).toHaveBeenCalledOnce();
		watch.disconnect();
		await vi.advanceTimersByTimeAsync(5000);
		expect(received).toEqual([second]);
		watch.reconnect();
		pending.resolve([...MockWorkspaceBuildLogs]);
		await vi.advanceTimersByTimeAsync(5000);
		expect(received).toEqual([second, third]);
		expect(onDone).toHaveBeenCalledOnce();
		expect(isActive).toHaveBeenCalledOnce();
		expect(fetchFinalLogs).toHaveBeenCalledTimes(2);
		expect(connections).toHaveLength(1);
	},
);

it("reports a forbidden connection without retrying an active resource", async () => {
	const { start, connect, onError } = setup();
	connect.mockRejectedValue(forbidden);
	await start();
	await vi.advanceTimersByTimeAsync(5000);
	expect(onError).toHaveBeenCalledExactlyOnceWith(forbidden);
	expect(connect).toHaveBeenCalledOnce();
});

it("resumes an async subscription once and stops when the resource becomes inaccessible", async () => {
	const { start, isActive, received, connections, onError } = setup();
	isActive.mockResolvedValueOnce(true).mockRejectedValue(forbidden);
	await start();
	connections[0].send([second]);
	connections[0].close();
	await vi.advanceTimersByTimeAsync(2000);
	connections[1].send([second, third]);
	connections[1].close();
	await vi.advanceTimersByTimeAsync(20000);
	expect(connections.map((c) => c.after)).toEqual([first.id, second.id]);
	expect(received).toEqual([second, third]);
	expect(onError).toHaveBeenCalledExactlyOnceWith(forbidden);
});
