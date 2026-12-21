import { act, renderHook } from "@testing-library/react";
import { API, SessionTokenCookie } from "#/api/api";
import { toast } from "#/components/Toaster/toast";
import {
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceAgentLogs,
} from "#/testHelpers/entities";
import { createQueryWrapper } from "#/testHelpers/renderHelpers";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import { useAgentLogs } from "./useAgentLogs";

const agentId = MockWorkspaceAgent.id;
const [first, , middle, last] = MockWorkspaceAgentLogs;

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

function mountLogs(enabled = true) {
	const servers = mockBrowserStreams();
	const view = renderHook(
		(props) => useAgentLogs({ ...props, workspaceId: MockWorkspace.id }),
		{ initialProps: { agentId, enabled }, wrapper: createQueryWrapper() },
	);
	return { ...view, servers };
}

it("clears logs and closes the connection when following is disabled", () => {
	const { result, rerender, servers } = mountLogs(false);
	expect(servers).toHaveLength(0);
	rerender({ agentId, enabled: true });
	act(() => servers[0].publishJson([first]));
	expect(result.current).toEqual([first]);
	rerender({ agentId, enabled: false });
	expect(servers[0].isConnectionOpen).toBe(false);
	expect(result.current).toEqual([]);
});

it("replaces the subscription and logs when switching agents", () => {
	const { result, rerender, servers } = mountLogs();
	act(() => servers[0].publishJson([first]));
	rerender({ agentId: "another-agent", enabled: true });
	expect(servers[0].isConnectionOpen).toBe(false);
	act(() => servers[1].publishJson([middle]));
	expect(result.current).toEqual([middle]);
});

it("sorts by timestamp and merges the final logs once the agent leaves the latest build", async () => {
	vi.useFakeTimers();
	const mockEarlyLog = {
		...first,
		id: last.id + 1,
		created_at: "2023-05-04T11:30:40Z",
	};
	vi.spyOn(API, "getWorkspace").mockResolvedValue({
		...MockWorkspace,
		latest_build: { ...MockWorkspace.latest_build, resources: [] },
	});
	vi.spyOn(API, "getWorkspaceAgentLogs").mockResolvedValue([
		mockEarlyLog,
		first,
		middle,
		last,
	]);
	const error = vi.spyOn(toast, "error");
	vi.spyOn(API, "getSessionToken").mockReturnValue("test-session");
	vi.spyOn(navigator, "userAgent", "get").mockReturnValue(
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.5 Safari/605.1.15",
	);
	const { result, servers } = mountLogs();
	const { searchParams } = servers[0].url;
	expect(searchParams.get(SessionTokenCookie)).toBe("test-session");
	expect(searchParams.has("no_compression")).toBe(true);
	act(() => {
		servers[0].publishJson([middle]);
		servers[0].publishJson([mockEarlyLog, first]);
	});
	expect(result.current).toEqual([mockEarlyLog, first, middle]);
	await act(async () => {
		servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
		await vi.advanceTimersByTimeAsync(20000);
	});
	expect(result.current).toEqual([mockEarlyLog, first, middle, last]);
	expect(error).not.toHaveBeenCalled();
});
