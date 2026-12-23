import { act, renderHook, waitFor } from "@testing-library/react";
import { API } from "#/api/api";
import { workspaceAgentContainersKey } from "#/api/queries/workspaces";
import { toast } from "#/components/Toaster/toast";
import {
	MockWorkspaceAgent,
	MockWorkspaceAgentDevcontainer,
	mockAxiosError,
} from "#/testHelpers/entities";
import {
	createQueryWrapper,
	createTestQueryClient,
} from "#/testHelpers/renderHelpers";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import { useAgentContainers } from "./useAgentContainers";

const queryKey = workspaceAgentContainersKey(MockWorkspaceAgent.id);

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

function mountContainers(agent = MockWorkspaceAgent) {
	const client = createTestQueryClient();
	const servers = mockBrowserStreams();
	const view = renderHook(() => useAgentContainers(agent), {
		wrapper: createQueryWrapper(client),
	});
	return { ...view, client, servers };
}

it("skips the initial request and watch for disconnected agents", () => {
	const getContainers = vi.spyOn(API, "getAgentContainers");
	const { result, servers } = mountContainers({
		...MockWorkspaceAgent,
		status: "disconnected",
	});
	expect(getContainers).not.toHaveBeenCalled();
	expect(servers).toHaveLength(0);
	expect(result.current).toBeUndefined();
});

it("does not subscribe when the initial container request is forbidden", async () => {
	vi.spyOn(API, "getAgentContainers").mockRejectedValue(
		mockAxiosError({ status: 403 }),
	);
	const { client, result, servers } = mountContainers();
	await waitFor(() =>
		expect(client.getQueryState(queryKey)?.status).toBe("error"),
	);
	expect(servers).toHaveLength(0);
	expect(result.current).toBeUndefined();
});

it("keeps watching after a failed refetch and replaces the cache with each snapshot", async () => {
	const error = vi.spyOn(toast, "error");
	vi.spyOn(API, "getAgentContainers")
		.mockResolvedValueOnce({
			devcontainers: [MockWorkspaceAgentDevcontainer],
			containers: [],
		})
		.mockRejectedValue(mockAxiosError({ status: 502 }));
	const { client, result, servers, unmount } = mountContainers();
	await waitFor(() =>
		expect(result.current).toEqual([MockWorkspaceAgentDevcontainer]),
	);
	await act(async () => {
		await client.refetchQueries({ queryKey });
	});
	expect(servers[0].isConnectionOpen).toBe(true);
	act(() =>
		servers[0].publishMessage(new MessageEvent("message", { data: "{" })),
	);
	expect(error).toHaveBeenCalledWith("Received a malformed stream message.");
	act(() => servers[0].publishJson({ containers: [], devcontainers: [] }));
	await waitFor(() => expect(result.current).toEqual([]));
	unmount();
	expect(servers[0].isConnectionOpen).toBe(false);
});

it("reports a stream that stays down until the next snapshot", async () => {
	const error = vi.spyOn(toast, "error").mockReturnValue("outage");
	const dismiss = vi.spyOn(toast, "dismiss");
	vi.spyOn(API, "getAgentContainers").mockResolvedValue({
		devcontainers: [],
		containers: [],
	});
	vi.useFakeTimers();
	const { servers } = mountContainers();
	await act(() => vi.advanceTimersByTimeAsync(0));
	const failLatest = () =>
		act(async () => {
			servers.at(-1)?.publishOpen(new Event("open"));
			servers.at(-1)?.publishClose(new CloseEvent("close", { code: 1006 }));
			await vi.advanceTimersByTimeAsync(15_000);
		});
	act(() => servers[0].publishJson({ containers: [], devcontainers: [] }));
	await failLatest();
	expect(error).not.toHaveBeenCalled();
	await failLatest();
	await failLatest();
	expect(error).toHaveBeenCalledOnce();
	expect(dismiss).not.toHaveBeenCalled();
	act(() => servers.at(-1)?.publishJson({ containers: [], devcontainers: [] }));
	expect(dismiss).toHaveBeenCalledExactlyOnceWith("outage");
});
