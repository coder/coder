import { MockWorkspaceBuildLogs } from "#/testHelpers/entities";
import { mockWebSocketServer } from "#/testHelpers/websocketServer";
import {
	createMockOneWayWebSocket,
	createMockWebSocket,
} from "#/testHelpers/websockets";
import {
	API,
	SessionTokenCookie,
	watchBuildLogsByBuildId,
	watchWorkspaceAgentLogs,
} from "./api";
import type {
	ServerSentEvent,
	WorkspaceAgentListContainersResponse,
} from "./typesGenerated";
import { watchSnapshots } from "./watchSnapshots";
import { WebSocketApi, type WebSocketTransport } from "./webSocketApi";

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

it("delivers the first snapshot from an asynchronous transport on every connection", async ({
	onTestFinished,
}) => {
	vi.useFakeTimers();
	const connections = [
		createMockWebSocket("ws://watch"),
		createMockWebSocket("ws://watch"),
	];
	const [[, original], [, retry]] = connections;
	let attempt = 0;
	const api = new WebSocketApi(async ({ onText }) => {
		const [socket, server] = connections[attempt++];
		socket.addEventListener("message", (event: MessageEvent<string>) =>
			onText?.(event.data),
		);
		server.publishJson({ type: "data", data: attempt });
		return socket;
	});
	const onSnapshot = vi.fn();
	const onServerError = vi.fn();
	const onParseError = vi.fn();
	const { dispose } = watchSnapshots<ServerSentEvent>({
		subscribe: (options) => api.watchWorkspace("workspace", options),
		onSnapshot,
		onServerError,
		onParseError,
	});
	onTestFinished(dispose);
	await vi.advanceTimersByTimeAsync(0);
	original.publishOpen(new Event("open"));
	original.publishJson({ type: "ping" });
	original.publishJson({ type: "data", data: "update" });
	original.publishMessage(new MessageEvent("message", { data: "{" }));
	original.publishJson({ type: "error", data: "unavailable" });
	expect(onServerError).toHaveBeenCalledExactlyOnceWith("unavailable");
	expect(onParseError).toHaveBeenCalledOnce();
	original.publishClose(new CloseEvent("close", { code: 1001 }));
	await vi.advanceTimersByTimeAsync(2000);
	retry.publishOpen(new Event("open"));
	retry.publishJson({ type: "data", data: "latest" });
	original.publishJson({ type: "data", data: "stale" });
	expect(onSnapshot.mock.calls).toEqual([
		[{ type: "data", data: 1 }],
		[{ type: "data", data: "update" }],
		[{ type: "data", data: 2 }],
		[{ type: "data", data: "latest" }],
	]);
});

it("delivers bare container snapshots immediately from a synchronous one-way socket", () => {
	const [socket, server] =
		createMockOneWayWebSocket<WorkspaceAgentListContainersResponse>();
	const onSnapshot = vi.fn();
	const watch = watchSnapshots({
		connect: () => socket,
		onSnapshot,
		onParseError: vi.fn(),
	});
	const snapshot = { containers: [], devcontainers: [] };
	server.publishJson(snapshot);
	watch.dispose();
	expect(onSnapshot).toHaveBeenCalledExactlyOnceWith(snapshot);
	expect(server.isConnectionOpen).toBe(false);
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

function setup() {
	const transport = vi.fn<WebSocketTransport<Promise<WebSocket>>>(
		async ({ apiRoute }) =>
			createMockWebSocket(`wss://example.test${apiRoute}`)[0],
	);
	return { api: new WebSocketApi(transport), transport };
}

it("sends only encoded API paths and stream parameters to an async transport", async () => {
	const { api, transport } = setup();
	expect(() => api.watchWorkspace("..")).toThrow("Invalid URL path segment");
	expect(transport).not.toHaveBeenCalled();
	const socket = await api.watchWorkspace("a/b?#");
	expect(socket.url).toBe(
		"wss://example.test/api/v2/workspaces/a%2Fb%3F%23/watch-ws",
	);
	await api.watchInboxNotifications({
		format: "plaintext",
		templates: ["one", "two"],
		targets: ["agent"],
	});
	expect(transport).toHaveBeenLastCalledWith({
		apiRoute: "/api/v2/notifications/inbox/watch",
		searchParams: {
			format: "plaintext",
			templates: "one,two",
			targets: "agent",
		},
	});
});

it("keeps follow cursors isolated across concurrent subscriptions", async () => {
	const { api, transport } = setup();
	await Promise.all([
		api.watchWorkspaceBuildLogs("a/b", { after: -1 }),
		api.watchWorkspaceAgentLogs("agent", { after: 0 }),
		api.watchWorkspaceBuildLogs("a/b", { after: 123 }),
		api.watchWorkspaceAgentLogs("other"),
	]);
	expect(transport.mock.calls.map(([request]) => request)).toEqual([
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
