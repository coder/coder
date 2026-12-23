import { act, renderHook } from "@testing-library/react";
import { API, SessionTokenCookie } from "#/api/api";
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
	const servers = mockBrowserStreams();
	const view = renderHook((id) => useWorkspaceBuildLogs(id), {
		initialProps: MockWorkspaceBuild.id,
		wrapper: createQueryWrapper(),
	});
	return { ...view, servers };
}

it("resumes a running build with a fresh token and reads the rest once it finishes", async () => {
	vi.useFakeTimers();
	vi.spyOn(API, "getWorkspaceBuild")
		.mockResolvedValueOnce({
			...MockWorkspaceBuild,
			job: { ...MockWorkspaceBuild.job, status: "running" },
		})
		.mockResolvedValue(MockWorkspaceBuild);
	const [first, second, third] = MockWorkspaceBuildLogs;
	const finalRead = vi
		.spyOn(API, "getWorkspaceBuildLogs")
		.mockResolvedValue([third]);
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
	expect(servers[1].url.searchParams.get(SessionTokenCookie)).toBe(
		"refreshed-session",
	);
	act(() => servers[1].publishJson(second));
	expect(result.current).toEqual([first, second]);
	await act(async () => {
		servers[1].publishClose(new CloseEvent("close", { code: 1006 }));
		await vi.advanceTimersByTimeAsync(20000);
	});
	expect(finalRead).toHaveBeenCalledWith(MockWorkspaceBuild.id, second.id);
	expect(result.current).toEqual([first, second, third]);
});

it("replaces the subscription and logs when the build changes", () => {
	const [first, second] = MockWorkspaceBuildLogs;
	const { servers, rerender, result } = mountLogs();
	act(() => servers[0].publishJson(first));
	expect(result.current).toEqual([first]);
	rerender("new-build");
	expect(servers[0].isConnectionOpen).toBe(false);
	act(() => servers[1].publishJson(second));
	expect(result.current).toEqual([second]);
});
