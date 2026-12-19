import { act, renderHook } from "@testing-library/react";
import { API, SessionTokenCookie } from "#/api/api";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockWorkspaceBuild,
	MockWorkspaceBuildLogs,
} from "#/testHelpers/entities";
import { createQueryWrapper } from "#/testHelpers/renderHelpers";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import { useWorkspaceBuildLogs } from "./useWorkspaceBuildLogs";

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

function mountLogs() {
	vi.useFakeTimers();
	const servers = mockBrowserStreams();
	const view = renderHook((id) => useWorkspaceBuildLogs(id), {
		initialProps: MockWorkspaceBuild.id,
		wrapper: createQueryWrapper(),
	});
	return { ...view, servers };
}

it("resumes a running build after a normal close and reconciles its tail exactly once", async () => {
	const status = vi
		.spyOn(API, "getWorkspaceBuild")
		.mockRejectedValueOnce(new Error("gateway unavailable"))
		.mockResolvedValueOnce({
			...MockWorkspaceBuild,
			job: { ...MockWorkspaceBuild.job, status: "running" },
		})
		.mockResolvedValue(MockWorkspaceBuild);
	const [first, second, third] = MockWorkspaceBuildLogs;
	vi.spyOn(API, "getWorkspaceBuildLogs").mockResolvedValue([
		first,
		second,
		third,
	]);
	const token = vi
		.spyOn(API, "getSessionToken")
		.mockReturnValue("test-session");
	const { result, servers } = mountLogs();
	expect(servers[0].url.searchParams.get(SessionTokenCookie)).toBe(
		"test-session",
	);
	token.mockReturnValue("refreshed-session");
	act(() => servers[0].publishJson(first));
	await act(async () => {
		servers[0].publishClose(
			new CloseEvent("close", { code: 1000, reason: "done" }),
		);
		await vi.advanceTimersByTimeAsync(5000);
	});
	expect(status).toHaveBeenCalledWith(MockWorkspaceBuild.id);
	expect(servers[1].url.searchParams.get("after")).toBe(String(first.id));
	expect(servers[1].url.searchParams.get(SessionTokenCookie)).toBe(
		"refreshed-session",
	);
	act(() => servers[1].publishJson(third));
	expect(result.current).toEqual([first, third]);
	await act(async () => {
		servers[1].publishOpen(new Event("open"));
		servers[1].publishClose(new CloseEvent("close", { code: 1006 }));
		await vi.advanceTimersByTimeAsync(20000);
	});
	expect(result.current).toEqual([first, second, third]);
	expect(servers).toHaveLength(2);
});

it("ignores previous build frames and pending completion checks when the ID changes", async () => {
	const check = createDeferred<typeof MockWorkspaceBuild>();
	vi.spyOn(API, "getWorkspaceBuild").mockReturnValue(check.promise);
	const fetchLogs = vi
		.spyOn(API, "getWorkspaceBuildLogs")
		.mockResolvedValue(MockWorkspaceBuildLogs);
	const { servers, rerender, result } = mountLogs();
	servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
	rerender("new-build");
	await act(async () => {
		servers[1].publishJson(MockWorkspaceBuildLogs[0]);
		servers[0].publishJson(MockWorkspaceBuildLogs[1]);
		check.resolve(MockWorkspaceBuild);
		await vi.advanceTimersByTimeAsync(20000);
	});
	expect(result.current).toEqual([MockWorkspaceBuildLogs[0]]);
	expect(fetchLogs).not.toHaveBeenCalled();
	expect(servers).toHaveLength(2);
});
