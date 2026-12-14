import { MockWorkspaceBuildLogs, mockAxiosError } from "#/testHelpers/entities";
import { createMockOneWayWebSocket } from "#/testHelpers/websockets";
import { followLogs } from "./followLogs";

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	vi.useRealTimers();
});

it("retries only the final read when a stream finishes during an outage", async ({
	onTestFinished,
}) => {
	const [socket, server] =
		createMockOneWayWebSocket<typeof MockWorkspaceBuildLogs>();
	const [previous, live, next] = MockWorkspaceBuildLogs;
	const connect = vi.fn(
		(
			_after: number,
			receive: (batch: typeof MockWorkspaceBuildLogs) => void,
		) => {
			receive([live]);
			return socket;
		},
	);
	const isActive = vi.fn().mockResolvedValue(false);
	const onLogs = vi.fn();
	const fetchFinalLogs = vi
		.fn()
		.mockRejectedValueOnce(mockAxiosError({ status: 502 }))
		.mockResolvedValue([previous, live, next]);
	onTestFinished(
		followLogs<typeof live>({
			initialAfter: previous.id,
			connect,
			isActive,
			fetchFinalLogs,
			onLogs,
			onError: vi.fn(),
		}).dispose,
	);
	server.publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(5000);
	expect(onLogs.mock.calls).toEqual([[[live]], [[next]]]);
	expect(isActive).toHaveBeenCalledOnce();
	expect(connect).toHaveBeenCalledOnce();
});

it("reports a forbidden connection without retrying an active resource", async ({
	onTestFinished,
}) => {
	const forbidden = mockAxiosError({ status: 403 });
	const connect = vi.fn().mockRejectedValue(forbidden);
	const onError = vi.fn();
	onTestFinished(
		followLogs({
			initialAfter: 0,
			connect,
			isActive: async () => true,
			fetchFinalLogs: vi.fn(),
			onLogs: vi.fn(),
			onError,
		}).dispose,
	);
	await vi.advanceTimersByTimeAsync(5000);
	expect(onError).toHaveBeenCalledExactlyOnceWith(forbidden);
	expect(connect).toHaveBeenCalledOnce();
});

it("resumes an asynchronous log subscription but stops if the resource becomes inaccessible", async ({
	onTestFinished,
}) => {
	const [first, server] =
		createMockOneWayWebSocket<typeof MockWorkspaceBuildLogs>();
	const [second, retry] =
		createMockOneWayWebSocket<typeof MockWorkspaceBuildLogs>();
	const [entry, next] = MockWorkspaceBuildLogs;
	const forbidden = mockAxiosError({ status: 403 });
	const received: typeof MockWorkspaceBuildLogs = [];
	const onError = vi.fn();
	const cursors: number[] = [];
	const { dispose } = followLogs<typeof entry>({
		initialAfter: -1,
		async connect(after, receive) {
			cursors.push(after);
			const socket = cursors.length === 1 ? first : second;
			socket.addEventListener("message", (event) => {
				if (!event.parseError) receive(event.parsedMessage);
			});
			return socket;
		},
		isActive: vi.fn().mockResolvedValueOnce(true).mockRejectedValue(forbidden),
		fetchFinalLogs: vi.fn(),
		onLogs: (logs) => received.push(...logs),
		onError,
	});
	onTestFinished(dispose);
	await vi.advanceTimersByTimeAsync(0);
	server.publishMessage(
		new MessageEvent("message", { data: JSON.stringify([entry]) }),
	);
	server.publishClose(new CloseEvent("close", { code: 1001 }));
	await vi.advanceTimersByTimeAsync(2000);
	retry.publishMessage(
		new MessageEvent("message", { data: JSON.stringify([entry, next]) }),
	);
	retry.publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(20000);
	expect(cursors).toEqual([-1, entry.id]);
	expect(received).toEqual([entry, next]);
	expect(onError).toHaveBeenCalledExactlyOnceWith(forbidden);
});
