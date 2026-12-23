import { act, render } from "@testing-library/react";
import { toast } from "#/components/Toaster/toast";
import { MockWorkspaceAgent } from "#/testHelpers/entities";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import { AgentMetadata } from "./AgentMetadata";

it("reconnects silently, follows the new agent and toasts once per outage", ({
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
	expect(servers).toHaveLength(2);
	expect(error).not.toHaveBeenCalled();

	rerender(
		<AgentMetadata agent={{ ...MockWorkspaceAgent, id: "another-agent" }} />,
	);
	expect(servers[1].isConnectionOpen).toBe(false);
	const next = servers[2];
	expect(next.url.pathname).toBe(
		"/api/v2/workspaceagents/another-agent/watch-metadata-ws",
	);
	act(() => {
		next.publishJson({ type: "data", data: [{ description: {} }] });
		next.publishJson({
			type: "error",
			data: { message: "Metadata unavailable" },
		});
	});
	expect(error).toHaveBeenCalledExactlyOnceWith(
		"Received an invalid snapshot.",
	);
	// A server error reconnects for a new snapshot.
	expect(next.isConnectionOpen).toBe(false);
	act(() => vi.advanceTimersByTime(2000));
	expect(servers).toHaveLength(4);
	const unavailable = {
		type: "error",
		data: { message: "Metadata unavailable" },
	};
	act(() => {
		servers[3].publishJson({ type: "data", data: [] });
		servers[3].publishJson(unavailable);
		vi.advanceTimersByTime(5000);
		servers[4].publishJson(unavailable);
	});
	// The snapshot ended the first outage, so only the next one's first error toasts.
	expect(error).toHaveBeenCalledTimes(2);
	expect(error).toHaveBeenLastCalledWith("Metadata unavailable");
	unmount();
	expect(servers.at(-1)?.isConnectionOpen).toBe(false);
});
