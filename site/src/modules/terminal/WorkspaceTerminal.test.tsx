import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { MockWorkspaceAgent } from "#/testHelpers/entities";
import { mockWebSocketServer } from "#/testHelpers/websocketServer";
import { WorkspaceTerminal } from "./WorkspaceTerminal";

vi.stubGlobal("jest", vi);
await import("jest-canvas-mock");

describe("WorkspaceTerminal", () => {
	it("reports content ready once, after the first output paints", async () => {
		const pty = mockWebSocketServer(
			`/api/v2/workspaceagents/${MockWorkspaceAgent.id}/pty`,
		);
		const initialResize = pty.nextMessage();
		const onContentReady = vi.fn();
		render(
			<WorkspaceTerminal
				emulator="xterm"
				agentId={MockWorkspaceAgent.id}
				reconnectionToken="workspace-terminal-test-reconnect-token"
				sessionId="0123456789abcdef0123456789abcdef"
				onContentReady={onContentReady}
			/>,
		);
		await initialResize;
		// Clearing the terminal on connect repaints without output.
		await new Promise((resolve) => requestAnimationFrame(resolve));
		expect(onContentReady).not.toHaveBeenCalled();

		pty.send(new TextEncoder().encode("first").buffer);
		await waitFor(() => expect(onContentReady).toHaveBeenCalledOnce());
		pty.send(new TextEncoder().encode("second").buffer);
		await screen.findByText("firstsecond");
		expect(onContentReady).toHaveBeenCalledOnce();
	});
});
