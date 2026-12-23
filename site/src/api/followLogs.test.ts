import { onTestFinished } from "vitest";
import { createDeferred } from "#/testHelpers/deferred";
import { MockWorkspaceBuildLogs, mockAxiosError } from "#/testHelpers/entities";
import { mockTransport } from "#/testHelpers/websockets";
import { WebSocketApi } from "./webSocketApi";

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	vi.useRealTimers();
});

const [first, second, third] = MockWorkspaceBuildLogs;
const forbidden = mockAxiosError({ status: 403 });

function setup() {
	const { open, servers } = mockTransport();
	const isActive = vi.fn(async () => true);
	const fetchFinalLogs = vi.fn(async () => [first, second, third]);
	const onError = vi.fn();
	const onDone = vi.fn();
	const received: typeof MockWorkspaceBuildLogs = [];
	const client = new WebSocketApi(async (request) => open(request));
	async function start() {
		const watch = client.followBuildLogs("build", {
			isActive,
			fetchFinalLogs,
			after: first.id,
			onError,
			onDone,
			onLogs: (logs) => received.push(...logs),
		});
		onTestFinished(watch.dispose);
		await vi.advanceTimersByTimeAsync(0);
		return watch;
	}
	return {
		start,
		open,
		isActive,
		fetchFinalLogs,
		onError,
		onDone,
		received,
		servers,
	};
}

it("delivers the final read once, excluding history before the initial cursor", async () => {
	const {
		start,
		isActive,
		fetchFinalLogs,
		received,
		servers,
		onDone,
		onError,
	} = setup();
	isActive.mockResolvedValue(false);
	const watch = await start();
	servers[0].publishJson(second);
	servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(0);
	expect(fetchFinalLogs).toHaveBeenCalledWith(
		"build",
		second.id,
		expect.any(AbortSignal),
	);
	expect(received).toEqual([second, third]);
	expect(onDone).toHaveBeenCalledOnce();
	expect(onError).not.toHaveBeenCalled();
	watch.reconnect();
	await vi.advanceTimersByTimeAsync(5000);
	expect(servers).toHaveLength(1);
});

it("repeats the whole completion check after a transient failure", async () => {
	const { start, isActive, fetchFinalLogs, received, servers, onDone } =
		setup();
	isActive.mockResolvedValue(false);
	fetchFinalLogs.mockRejectedValueOnce(mockAxiosError({ status: 502 }));
	await start();
	servers[0].publishJson(second);
	servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(5000);
	expect(isActive).toHaveBeenCalledTimes(2);
	expect(received).toEqual([second, third]);
	expect(onDone).toHaveBeenCalledOnce();
	expect(servers).toHaveLength(1);
});

it("ignores a final read that resolves after a pause", async () => {
	const { start, isActive, fetchFinalLogs, received, servers, onDone } =
		setup();
	isActive.mockResolvedValue(false);
	const pending = createDeferred<typeof MockWorkspaceBuildLogs>();
	fetchFinalLogs.mockReturnValueOnce(pending.promise);
	const watch = await start();
	servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(0);
	watch.disconnect();
	pending.resolve([...MockWorkspaceBuildLogs]);
	await vi.advanceTimersByTimeAsync(5000);
	expect(received).toEqual([]);
	expect(onDone).not.toHaveBeenCalled();
	watch.reconnect();
	await vi.advanceTimersByTimeAsync(0);
	expect(servers).toHaveLength(2);
});

it("reports a forbidden connection without retrying an active resource", async () => {
	const { start, open, onError } = setup();
	open.mockImplementation(() => {
		throw forbidden;
	});
	await start();
	await vi.advanceTimersByTimeAsync(5000);
	expect(onError).toHaveBeenCalledExactlyOnceWith(forbidden);
	expect(open).toHaveBeenCalledOnce();
});

it("resumes an async subscription once and stops when the resource becomes inaccessible", async () => {
	const { start, isActive, received, open, servers, onError } = setup();
	isActive.mockResolvedValueOnce(true).mockRejectedValue(forbidden);
	await start();
	servers[0].publishJson(second);
	servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(2000);
	servers[1].publishJson(second);
	servers[1].publishJson(third);
	servers[1].publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(20000);
	expect(
		open.mock.calls.map(([request]) => request.searchParams?.after),
	).toEqual([String(first.id), String(second.id)]);
	expect(received).toEqual([second, third]);
	expect(onError).toHaveBeenCalledExactlyOnceWith(forbidden);
});
