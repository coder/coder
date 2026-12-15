import {
	MockNotification,
	MockWorkspace,
	MockWorkspaceAgentLogs,
	MockWorkspaceAgentMetadata,
	MockWorkspaceBuildLogs,
} from "#/testHelpers/entities";
import { mockWebSocketServer } from "#/testHelpers/websocketServer";
import {
	createMockOneWayWebSocket,
	createMockWebSocket,
	type MockWebSocketServer,
} from "#/testHelpers/websockets";
import {
	API,
	SessionTokenCookie,
	watchBuildLogsByBuildId,
	watchWorkspaceAgentLogs,
} from "./api";
import type { WorkspaceAgentListContainersResponse } from "./typesGenerated";
import { watchSnapshots } from "./watchSnapshots";
import { WebSocketApi, type WebSocketTransport } from "./webSocketApi";

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

function mockTransport() {
	const servers: MockWebSocketServer[] = [];
	const open = vi.fn<WebSocketTransport<WebSocket>>(({ apiRoute, onText }) => {
		const [socket, server] = createMockWebSocket(
			`wss://example.test${apiRoute}`,
		);
		servers.push(server);
		socket.addEventListener("message", (event: MessageEvent<string>) =>
			onText?.(event.data),
		);
		return socket;
	});
	return { open, servers };
}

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

const mockEmptyContainerList: WorkspaceAgentListContainersResponse = {
	containers: [],
	devcontainers: [],
};

it("delivers bare container snapshots immediately from a synchronous one-way socket", () => {
	const [socket, server] =
		createMockOneWayWebSocket<WorkspaceAgentListContainersResponse>();
	const onSnapshot = vi.fn();
	const watch = watchSnapshots({
		connect: () => socket,
		onSnapshot,
		onParseError: vi.fn(),
	});
	server.publishJson(mockEmptyContainerList);
	watch.dispose();
	expect(onSnapshot).toHaveBeenCalledExactlyOnceWith(mockEmptyContainerList);
	expect(server.isConnectionOpen).toBe(false);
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
	expect(onContainers).toHaveBeenCalledExactlyOnceWith(mockEmptyContainerList);
	expect(onError).toHaveBeenCalledTimes(2);
});

it("resubscribes to filtered inbox events without replaying old connections", async ({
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
	servers[0].publishJson({ notification: null, unread_count: 0 });
	expect(onError).toHaveBeenCalledOnce();
	servers[0].publishClose(new CloseEvent("close"));
	await vi.advanceTimersByTimeAsync(2000);
	const mockInboxNotification = {
		notification: MockNotification,
		unread_count: 3,
	};
	servers[0].publishJson({ ...mockInboxNotification, unread_count: 2 });
	servers[1].publishJson(mockInboxNotification);
	expect(onMessage).toHaveBeenCalledExactlyOnceWith(mockInboxNotification);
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
	const client = new WebSocketApi(open, {
		buildLogs: {
			isActive,
			fetchFinalLogs: async () => MockWorkspaceBuildLogs.slice(0, 2),
		},
		agentLogs: { isActive, fetchFinalLogs: async () => MockWorkspaceAgentLogs },
	});
	const builds: typeof MockWorkspaceBuildLogs = [];
	const agents: typeof MockWorkspaceAgentLogs = [];
	const onError = vi.fn();
	const onDone = vi.fn();
	const buildWatch = client.followWorkspaceBuildLogs("build", {
		onLogs: (logs) => builds.push(...logs),
		onError,
		onDone,
	});
	const agentWatch = client.followWorkspaceAgentLogs("agent", {
		noCompression: true,
		onLogs: (logs) => agents.push(...logs),
		onError,
		onDone,
	});
	onTestFinished(buildWatch.dispose);
	onTestFinished(agentWatch.dispose);
	const [build, agent] = servers;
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

it("uses the current embedded token only for build logs and recovers from malformed frames", async ({
	onTestFinished,
}) => {
	const agents = mockWebSocketServer("/api/v2/workspaceagents/agent/logs");
	const builds = mockWebSocketServer("/api/v2/workspacebuilds/build/logs");
	const token = vi
		.spyOn(API, "getSessionToken")
		.mockReturnValue("test-session");
	vi.spyOn(navigator, "userAgent", "get").mockReturnValue(
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.5 Safari/605.1.15",
	);
	const agent = watchWorkspaceAgentLogs("agent", { after: 0 });
	onTestFinished(() => agent.close());
	const params = (await agents.connection()).url.searchParams;
	expect(params.has(SessionTokenCookie)).toBe(false);
	expect(params.has("no_compression")).toBe(true);
	const onMessage = vi.fn();
	const onError = vi.fn();
	function openBuildLogs() {
		const socket = watchBuildLogsByBuildId("build", { onMessage, onError });
		onTestFinished(() => socket.close());
	}
	openBuildLogs();
	const server = await builds.connection();
	expect(server.url.searchParams.get(SessionTokenCookie)).toBe("test-session");
	server.send("{");
	server.send(JSON.stringify(MockWorkspaceBuildLogs[0]));
	await vi.waitFor(() =>
		expect(onMessage).toHaveBeenCalledExactlyOnceWith(
			MockWorkspaceBuildLogs[0],
		),
	);
	expect(onError).toHaveBeenCalledOnce();
	token.mockReturnValue("refreshed-session");
	openBuildLogs();
	const refreshed = await builds.connection(1);
	expect(refreshed.url.searchParams.get(SessionTokenCookie)).toBe(
		"refreshed-session",
	);
});

it("rejects invalid IDs before retrying and encodes paths for single connections", async () => {
	const { open } = mockTransport();
	const api = new WebSocketApi(async (request) => open(request));
	expect(() =>
		api.watchWorkspace("..", { onMessage: vi.fn(), onError: vi.fn() }),
	).toThrow("Invalid URL path segment");
	expect(open).not.toHaveBeenCalled();
	const socket = await api.openWorkspace("a/b?#");
	expect(socket.url).toBe(
		"wss://example.test/api/v2/workspaces/a%2Fb%3F%23/watch-ws",
	);
	expect(open).toHaveBeenCalledOnce();
});

it("keeps follow cursors isolated across concurrent subscriptions", async () => {
	const { open } = mockTransport();
	const api = new WebSocketApi(async (request) => open(request));
	await Promise.all([
		api.openWorkspaceBuildLogs("a/b", { after: -1 }),
		api.openWorkspaceAgentLogs("agent", { after: 0 }),
		api.openWorkspaceBuildLogs("a/b", { after: 123 }),
		api.openWorkspaceAgentLogs("other"),
	]);
	expect(open.mock.calls.map(([request]) => request)).toEqual([
		{
			apiRoute: "/api/v2/workspacebuilds/a%2Fb/logs",
			searchParams: { follow: "true", after: "-1" },
		},
		{
			apiRoute: "/api/v2/workspaceagents/agent/logs",
			searchParams: { follow: "true", after: "0" },
		},
		{
			apiRoute: "/api/v2/workspacebuilds/a%2Fb/logs",
			searchParams: { follow: "true", after: "123" },
		},
		{
			apiRoute: "/api/v2/workspaceagents/other/logs",
			searchParams: { follow: "true" },
		},
	]);
});
