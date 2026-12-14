import { MockWorkspaceBuildLogs } from "#/testHelpers/entities";
import { createMockWebSocket } from "#/testHelpers/websockets";
import {
	API,
	SessionTokenCookie,
	watchBuildLogsByBuildId,
	watchWorkspaceAgentLogs,
} from "./api";
import type { ServerSentEvent } from "./typesGenerated";
import { watchSnapshots } from "./watchSnapshots";
import { WebSocketApi, type WebSocketRequest } from "./webSocketApi";

it("delivers the first snapshot from an asynchronous transport on every connection", async ({
	onTestFinished,
}) => {
	vi.useFakeTimers();
	onTestFinished(() => {
		vi.useRealTimers();
	});
	const [first, original] = createMockWebSocket("ws://watch");
	const [second, retry] = createMockWebSocket("ws://watch");
	const workspace = vi.fn(async () => second).mockResolvedValueOnce(first);
	const api = new WebSocketApi(workspace);
	const onSnapshot = vi.fn();
	const onServerError = vi.fn();
	const onParseError = vi.fn();
	const { dispose } = watchSnapshots<ServerSentEvent>({
		connect: (signal) => api.watchWorkspace("workspace", { signal }),
		onSnapshot,
		onServerError,
		onParseError,
	});
	onTestFinished(dispose);
	await vi.advanceTimersByTimeAsync(0);
	const frame = (data: string) =>
		new MessageEvent("message", {
			data: JSON.stringify({ type: "data", data }),
		});
	original.publishOpen(new Event("open"));
	original.publishMessage(
		new MessageEvent("message", { data: JSON.stringify({ type: "ping" }) }),
	);
	original.publishMessage(frame("first"));
	original.publishMessage(new MessageEvent("message", { data: "{" }));
	original.publishMessage(
		new MessageEvent("message", {
			data: JSON.stringify({ type: "error", data: "unavailable" }),
		}),
	);
	expect(onServerError).toHaveBeenCalledExactlyOnceWith("unavailable");
	expect(onParseError).toHaveBeenCalledOnce();
	original.publishClose(new CloseEvent("close", { code: 1001 }));
	await vi.advanceTimersByTimeAsync(2000);
	retry.publishOpen(new Event("open"));
	retry.publishMessage(frame("second"));
	original.publishMessage(frame("stale"));
	expect(onSnapshot.mock.calls).toEqual([
		[{ type: "data", data: "first" }],
		[{ type: "data", data: "second" }],
	]);
});

it("limits embedded credentials to the native build stream and recovers from malformed frames", ({
	onTestFinished,
}) => {
	const connections: ReturnType<typeof createMockWebSocket>[] = [];
	function MockSocket(url: string) {
		const pair = createMockWebSocket(url);
		connections.push(pair);
		return pair[0];
	}
	vi.stubGlobal("WebSocket", MockSocket);
	const token = vi
		.spyOn(API, "getSessionToken")
		.mockReturnValue("test-session");
	const ua = vi
		.spyOn(navigator, "userAgent", "get")
		.mockReturnValue(
			"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.5 Safari/605.1.15",
		);
	onTestFinished(() => {
		vi.unstubAllGlobals();
		token.mockRestore();
		ua.mockRestore();
	});
	const agent = watchWorkspaceAgentLogs("agent", { after: 0 });
	const params = new URL(agent.url).searchParams;
	expect(params.has(SessionTokenCookie)).toBe(false);
	expect(params.has("no_compression")).toBe(true);
	const onMessage = vi.fn();
	const onError = vi.fn();
	const build = watchBuildLogsByBuildId("build", { onMessage, onError });
	expect(new URL(build.url).searchParams.get(SessionTokenCookie)).toBe(
		"test-session",
	);
	const [, server] = connections[1];
	server.publishMessage(new MessageEvent("message", { data: "{" }));
	server.publishMessage(
		new MessageEvent("message", {
			data: JSON.stringify(MockWorkspaceBuildLogs[0]),
		}),
	);
	expect(onError).toHaveBeenCalledOnce();
	expect(onMessage).toHaveBeenCalledExactlyOnceWith(MockWorkspaceBuildLogs[0]);
	agent.close();
	build.close();
});

function setup() {
	const transport = vi.fn(
		async (request: WebSocketRequest) =>
			createMockWebSocket(`wss://example.test${request.apiRoute}`)[0],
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
