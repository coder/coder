import {
	MockNotification,
	MockWorkspace,
	MockWorkspaceAgentLogs,
	MockWorkspaceAgentMetadata,
	MockWorkspaceBuildLogs,
} from "#/testHelpers/entities";
import { mockWebSocketServer } from "#/testHelpers/websocketServer";
import { mockTransport } from "#/testHelpers/websockets";
import type { SubscriptionOptions } from "#/utils/webSocketReconnectController";
import { API, SessionTokenCookie } from "./api";
import { WebSocketApi } from "./webSocketApi";

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

it("delivers the first snapshot from an asynchronous transport on every connection", async ({
	onTestFinished,
}) => {
	vi.useFakeTimers();
	const { open, servers } = mockTransport();
	const api = new WebSocketApi(async (request) => {
		const socket = open(request);
		servers[servers.length - 1].publishJson({
			type: "data",
			data: { ...MockWorkspace, name: `attempt-${servers.length}` },
		});
		return socket;
	});
	const names: string[] = [];
	const onError = vi.fn();
	const states: string[] = [];
	const watch = api.watchWorkspace(MockWorkspace.id, {
		onMessage: (workspace) => names.push(workspace.name),
		onError,
		onStateChange: (state) => states.push(state),
	});
	onTestFinished(watch.dispose);
	await vi.advanceTimersByTimeAsync(0);
	const [original] = servers;
	original.publishOpen(new Event("open"));
	original.publishJson({ type: "ping" });
	original.publishJson({
		type: "data",
		data: { ...MockWorkspace, name: "update" },
	});
	original.publishJson({ type: "data", data: { id: MockWorkspace.id } });
	original.publishJson({
		type: "data",
		data: { ...MockWorkspace, id: "unrelated" },
	});
	original.publishMessage(new MessageEvent("message", { data: "{" }));
	original.publishJson({ type: "error", data: "unavailable" });
	expect(onError).toHaveBeenCalledTimes(4);
	expect(onError).toHaveBeenLastCalledWith("unavailable");
	original.publishClose(new CloseEvent("close", { code: 1001 }));
	await vi.advanceTimersByTimeAsync(2000);
	servers[1].publishOpen(new Event("open"));
	original.publishJson({ type: "data", data: MockWorkspace });
	expect(names).toEqual(["attempt-1", "update", "attempt-2"]);
	expect(watch.state).toBe("open");
	expect(states).toEqual([
		"connecting",
		"open",
		"retrying",
		"connecting",
		"open",
	]);
});

it("reconnects with growing backoff while the server sends errors", async ({
	onTestFinished,
}) => {
	vi.useFakeTimers();
	const { open, servers } = mockTransport();
	const delays: number[] = [];
	const watch = new WebSocketApi(open).watchWorkspace(MockWorkspace.id, {
		onMessage: vi.fn(),
		onError: vi.fn(),
		retryPolicy: {
			jitter: 0,
			onRetryScheduled: ({ delayMs }) => delays.push(delayMs),
		},
	});
	onTestFinished(watch.dispose);
	for (const delay of [1000, 2000]) {
		const server = servers[servers.length - 1];
		server.publishOpen(new Event("open"));
		server.publishJson({ type: "error", data: "subscribe failed" });
		expect(server.isConnectionOpen).toBe(false);
		await vi.advanceTimersByTimeAsync(delay);
	}
	expect(servers).toHaveLength(3);
	expect(delays).toEqual([1000, 2000]);
});

const uuid = "4aa23000-526a-481f-a007-0f20b98b1e12";
it.each([
	uuid.toUpperCase(),
	uuid.replaceAll("-", ""),
	`{${uuid}}`,
	`urn:uuid:${uuid}`,
])("accepts only the watched workspace for UUID %s", (alias) => {
	const { open, servers } = mockTransport();
	const mockWorkspace = { ...MockWorkspace, id: uuid };
	const onMessage = vi.fn();
	const watch = new WebSocketApi(open).watchWorkspace(alias, {
		onMessage,
		onError: vi.fn(),
	});
	servers[0].publishJson({ type: "data", data: mockWorkspace });
	servers[0].publishJson({
		type: "data",
		data: { ...mockWorkspace, id: "4aa23000-526a-481f-a007-0f20b98b1e13" },
	});
	watch.dispose();
	expect(onMessage).toHaveBeenCalledExactlyOnceWith(mockWorkspace);
});

it("runs client defaults before caller hooks and tracks undisposed subscriptions", async () => {
	vi.useFakeTimers();
	const { open, servers } = mockTransport();
	const calls: string[] = [];
	const defaults = vi.fn(
		(): SubscriptionOptions => ({
			onStateChange: (state) => calls.push(`client ${state}`),
			retryPolicy: {
				shouldRetry({ type }) {
					calls.push(`client check ${type}`);
					return type !== "error";
				},
			},
		}),
	);
	const api = new WebSocketApi(open, defaults);
	const watch = api.watchWorkspace(MockWorkspace.id, {
		onMessage() {},
		onError() {},
		onStateChange: (state) => calls.push(`caller ${state}`),
		retryPolicy: {
			shouldRetry() {
				calls.push("caller check");
				return true;
			},
		},
	});

	servers[0].publishClose(new CloseEvent("close", { code: 1001 }));
	await vi.advanceTimersByTimeAsync(2000);
	servers[1].publishError(new Event("error"));
	await vi.advanceTimersByTimeAsync(0);
	expect(calls).toEqual([
		"client connecting",
		"caller connecting",
		"client retrying",
		"caller retrying",
		"client check close",
		"caller check",
		"client connecting",
		"caller connecting",
		"client retrying",
		"caller retrying",
		"client check error",
		"client disconnected",
		"caller disconnected",
	]);

	const logs = api.followBuildLogs("build", {
		isActive: async () => true,
		fetchFinalLogs: async () => [],
		onLogs() {},
		onError() {},
	});
	expect(defaults.mock.calls).toEqual([
		[`/api/v2/workspaces/${MockWorkspace.id}/watch-ws`],
		["/api/v2/workspacebuilds/build/logs"],
	]);
	expect([...api.subscriptions]).toEqual([watch, logs]);
	watch.dispose();
	logs.dispose();
	expect(api.subscriptions.size).toBe(0);
});

it("unwraps agent metadata events but keeps bare container lists intact", ({
	onTestFinished,
}) => {
	const { open, servers } = mockTransport();
	const client = new WebSocketApi(open);
	const onMetadata = vi.fn();
	const onContainers = vi.fn();
	const onError = vi.fn();
	onTestFinished(
		client.watchAgentMetadata("agent", { onMessage: onMetadata, onError })
			.dispose,
	);
	onTestFinished(
		client.watchAgentContainers("agent", { onMessage: onContainers, onError })
			.dispose,
	);
	servers[0].publishJson({ type: "data", data: [MockWorkspaceAgentMetadata] });
	servers[0].publishJson({
		type: "data",
		data: [{ description: MockWorkspaceAgentMetadata.description }],
	});
	servers[0].publishJson({ type: "data", data: [] });
	servers[1].publishJson([]);
	servers[1].publishJson({ containers: null, devcontainers: null });
	expect(onMetadata).toHaveBeenCalledTimes(2);
	expect(onMetadata).toHaveBeenNthCalledWith(1, [MockWorkspaceAgentMetadata]);
	expect(onMetadata).toHaveBeenNthCalledWith(2, []);
	expect(onContainers).toHaveBeenCalledExactlyOnceWith({
		containers: [],
		devcontainers: [],
	});
	expect(onError).toHaveBeenCalledTimes(2);
});

it("reconnects to filtered inbox events without replaying old connections", async ({
	onTestFinished,
}) => {
	vi.useFakeTimers();
	const { open, servers } = mockTransport();
	const client = new WebSocketApi(open);
	const onMessage = vi.fn();
	const onError = vi.fn();
	const watch = client.watchInboxNotifications({
		format: "plaintext",
		templates: ["one", "two"],
		targets: ["agent"],
		onMessage,
		onError,
	});
	onTestFinished(watch.dispose);
	for (const notification of [
		null,
		{ id: "partial", title: "partial" },
		{ ...MockNotification, actions: [null] },
	]) {
		servers[0].publishJson({ notification, unread_count: 0 });
	}
	expect(onError).toHaveBeenCalledTimes(3);
	servers[0].publishClose(new CloseEvent("close"));
	await vi.advanceTimersByTimeAsync(2000);
	const mockInboxNotification = {
		notification: MockNotification,
		unread_count: 3,
	};
	servers[0].publishJson({ ...mockInboxNotification, unread_count: 2 });
	servers[1].publishJson(mockInboxNotification);
	expect(onMessage).toHaveBeenCalledExactlyOnceWith(mockInboxNotification);
	servers[1].publishJson({
		notification: { ...MockNotification, actions: null, targets: null },
		unread_count: 4,
	});
	expect(onMessage).toHaveBeenLastCalledWith({
		notification: { ...MockNotification, actions: [], targets: [] },
		unread_count: 4,
	});
	expect(open.mock.calls[1][0].searchParams).toEqual({
		format: "plaintext",
		templates: "one,two",
		targets: "agent",
	});
});

it("normalizes log frames and checks the correct resource before fetching the final logs", async ({
	onTestFinished,
}) => {
	vi.useFakeTimers();
	const { open, servers } = mockTransport();
	const isActive = vi.fn(async (id: string) => id === "agent");
	const client = new WebSocketApi(open);
	const builds: typeof MockWorkspaceBuildLogs = [];
	const agents: typeof MockWorkspaceAgentLogs = [];
	const onError = vi.fn();
	const onDone = vi.fn();
	const buildWatch = client.followBuildLogs("build", {
		isActive,
		fetchFinalLogs: async () => MockWorkspaceBuildLogs.slice(0, 2),
		onLogs: (logs) => builds.push(...logs),
		onError,
		onDone,
	});
	const agentWatch = client.followAgentLogs("agent", {
		isActive,
		fetchFinalLogs: async () => MockWorkspaceAgentLogs,
		noCompression: true,
		onLogs: (logs) => agents.push(...logs),
		onError,
		onDone,
	});
	onTestFinished(buildWatch.dispose);
	onTestFinished(agentWatch.dispose);
	const [build, agent] = servers;
	build.publishJson([MockWorkspaceBuildLogs[1]]);
	agent.publishJson(MockWorkspaceAgentLogs[2]);
	agent.publishJson([{ ...MockWorkspaceAgentLogs[0], id: 1.5 }]);
	build.publishJson({ id: MockWorkspaceBuildLogs[1].id });
	agent.publishJson([
		MockWorkspaceAgentLogs[2],
		{ id: MockWorkspaceAgentLogs[3].id },
	]);
	build.publishJson({ ...MockWorkspaceBuildLogs[1], log_source: "unknown" });
	build.publishJson({ ...MockWorkspaceBuildLogs[1], log_level: "unknown" });
	agent.publishJson([{ ...MockWorkspaceAgentLogs[2], level: "unknown" }]);
	expect(onError).toHaveBeenCalledTimes(8);
	onError.mockClear();
	build.publishJson(MockWorkspaceBuildLogs[0]);
	agent.publishJson(MockWorkspaceAgentLogs.slice(0, 2));
	expect(builds).toEqual(MockWorkspaceBuildLogs.slice(0, 1));
	expect(agents).toEqual(MockWorkspaceAgentLogs.slice(0, 2));
	build.publishClose(new CloseEvent("close", { code: 1000 }));
	agent.publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(2000);
	expect(open.mock.calls.map(([request]) => request.searchParams)).toEqual([
		{ follow: "true", after: "-1" },
		{ follow: "true", after: "0", no_compression: "" },
		{
			follow: "true",
			after: String(MockWorkspaceAgentLogs[1].id),
			no_compression: "",
		},
	]);
	isActive.mockResolvedValue(false);
	servers[2].publishClose(new CloseEvent("close", { code: 1000 }));
	await vi.advanceTimersByTimeAsync(5000);
	expect(isActive.mock.calls.map(([id]) => id)).toEqual([
		"build",
		"agent",
		"agent",
	]);
	expect(builds).toEqual(MockWorkspaceBuildLogs.slice(0, 2));
	expect(agents).toEqual(MockWorkspaceAgentLogs);
	expect(buildWatch.state).toBe("disconnected");
	expect(agentWatch.state).toBe("disconnected");
	expect(onDone).toHaveBeenCalledTimes(2);
	expect(onError).not.toHaveBeenCalled();
});

it("reads the current embedded token on each attempt and hides malformed frames", async ({
	onTestFinished,
}) => {
	const builds = mockWebSocketServer("/api/v2/workspacebuilds/build/logs");
	const token = vi
		.spyOn(API, "getSessionToken")
		.mockReturnValue("test-session");
	const onLogs = vi.fn();
	const onError = vi.fn();
	onTestFinished(
		API.streams.followBuildLogs("build", {
			retryPolicy: { baseMs: 0 },
			isActive: async () => true,
			fetchFinalLogs: async () => [],
			onLogs,
			onError,
		}).dispose,
	);
	const server = await builds.connection();
	expect(server.url.searchParams.get(SessionTokenCookie)).toBe("test-session");
	server.send("private-log-data");
	server.send(JSON.stringify(MockWorkspaceBuildLogs[0]));
	await vi.waitFor(() =>
		expect(onLogs).toHaveBeenCalledExactlyOnceWith([MockWorkspaceBuildLogs[0]]),
	);
	expect(onError).toHaveBeenCalledOnce();
	expect(String(onError.mock.calls[0][0])).not.toContain("private-log-data");

	token.mockReturnValue("refreshed-session");
	server.close(1000, "done");
	const { searchParams } = (await builds.connection(1)).url;
	expect(searchParams.get(SessionTokenCookie)).toBe("refreshed-session");
	expect(searchParams.get("after")).toBe(String(MockWorkspaceBuildLogs[0].id));
});

it("rejects invalid IDs before retrying and encodes workspace paths", ({
	onTestFinished,
}) => {
	const { open } = mockTransport();
	const api = new WebSocketApi(open);
	const options = { onMessage: vi.fn(), onError: vi.fn() };
	expect(() => api.watchWorkspace("..", options)).toThrow(
		"Invalid URL path segment",
	);
	expect(open).not.toHaveBeenCalled();
	onTestFinished(api.watchWorkspace("a/b?#", options).dispose);
	expect(open.mock.calls[0][0].apiRoute).toBe(
		"/api/v2/workspaces/a%2Fb%3F%23/watch-ws",
	);
});
