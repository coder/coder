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

it("retains the initial list through a disconnect and accepts valid snapshots after malformed JSON", async () => {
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
	vi.useFakeTimers();
	await act(async () => {
		await client.refetchQueries({ queryKey });
		await vi.advanceTimersByTimeAsync(0);
	});
	expect(servers[0].isConnectionOpen).toBe(true);
	await act(async () => {
		servers[0].publishError(new Event("error"));
		await vi.advanceTimersByTimeAsync(2000);
	});
	expect(error).not.toHaveBeenCalled();
	act(() =>
		servers[1].publishMessage(new MessageEvent("message", { data: "{" })),
	);
	expect(error).toHaveBeenCalledWith(
		"Failed to update containers.",
		expect.anything(),
	);
	expect(result.current).toEqual([MockWorkspaceAgentDevcontainer]);
	await act(async () => {
		servers[1].publishJson({ containers: [], devcontainers: [] });
		await vi.advanceTimersByTimeAsync(1);
	});
	expect(result.current).toEqual([]);
	unmount();
	expect(servers[1].isConnectionOpen).toBe(false);
});
