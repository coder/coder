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
	const client = new WebSocketApi(async (request) => open(request), {
		buildLogs: { isActive, fetchFinalLogs },
	});
	async function start() {
		const watch = client.followWorkspaceBuildLogs("build", {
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

it("retries only the final read and excludes history before the initial cursor", async () => {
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
	fetchFinalLogs.mockResolvedValueOnce([{ ...third, id: 1.5 }]);
	const watch = await start();
	servers[0].publishJson(second);
	servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(0);
	expect(onDone).not.toHaveBeenCalled();
	expect(onError).toHaveBeenCalledOnce();
	await vi.advanceTimersByTimeAsync(5000);
	expect(received).toEqual([second, third]);
	expect(onDone).toHaveBeenCalledOnce();
	watch.reconnect();
	expect(isActive).toHaveBeenCalledOnce();
	expect(servers).toHaveLength(1);
});

it.each(["in flight", "in backoff"])(
	"resumes only the final read when paused %s",
	async (phase) => {
		const { start, isActive, fetchFinalLogs, received, servers, onDone } =
			setup();
		isActive.mockResolvedValue(false);
		const pending = createDeferred<typeof MockWorkspaceBuildLogs>();
		if (phase === "in flight")
			fetchFinalLogs.mockReturnValueOnce(pending.promise);
		else fetchFinalLogs.mockRejectedValueOnce(mockAxiosError({ status: 502 }));
		const watch = await start();
		servers[0].publishJson(second);
		servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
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
		expect(servers).toHaveLength(1);
	},
);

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
