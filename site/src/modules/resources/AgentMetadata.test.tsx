import { act, render } from "@testing-library/react";
import { toast } from "#/components/Toaster/toast";
import { MockWorkspaceAgent } from "#/testHelpers/entities";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import { AgentMetadata } from "./AgentMetadata";

it("retries a clean close and cancels the old metadata retry when switching agents", ({
	onTestFinished,
}) => {
	vi.useFakeTimers();
	const servers = mockBrowserStreams();
	const error = vi.spyOn(toast, "error");

	onTestFinished(() => {
		vi.useRealTimers();
		error.mockRestore();
	});
	const { rerender, unmount } = render(
		<AgentMetadata agent={MockWorkspaceAgent} />,
	);
	act(() => {
		servers[0].publishClose(new CloseEvent("close", { code: 1000 }));
		vi.advanceTimersByTime(2000);
	});
	act(() => servers[1].publishError(new Event("error")));
	rerender(
		<AgentMetadata agent={{ ...MockWorkspaceAgent, id: "another-agent" }} />,
	);
	act(() => {
		vi.advanceTimersByTime(10000);
	});
	expect(servers).toHaveLength(3);
	expect(servers[2].url.pathname).toBe(
		"/api/v2/workspaceagents/another-agent/watch-metadata-ws",
	);
	expect(error).not.toHaveBeenCalled();
	const next = servers[2];
	act(() => {
		next.publishJson({
			type: "error",
			data: { message: "Metadata unavailable" },
		});
		next.publishJson({
			type: "data",
			data: [
				{
					description: { key: "cpu", display_name: "CPU" },
					result: { value: "1%", error: "" },
				},
			],
		});
	});
	expect(error).toHaveBeenCalledWith("Metadata unavailable");
	expect(error).toHaveBeenCalledTimes(2);
	unmount();
	expect(next.isConnectionOpen).toBe(false);
});
