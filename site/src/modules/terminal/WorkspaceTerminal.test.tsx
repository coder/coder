import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { MockWorkspaceAgent } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { mockWebSocketServer } from "#/testHelpers/websocketServer";
import { coarsePointerMediaQuery } from "#/utils/mobile";
import { WorkspaceTerminal } from "./WorkspaceTerminal";

vi.stubGlobal("jest", vi);
await import("jest-canvas-mock");

vi.stubGlobal(
	"matchMedia",
	(query: string): MediaQueryList => ({
		matches: query === coarsePointerMediaQuery,
		media: query,
		onchange: null,
		addListener: vi.fn(),
		removeListener: vi.fn(),
		addEventListener: vi.fn(),
		removeEventListener: vi.fn(),
		dispatchEvent: vi.fn(),
	}),
);

type PtyServer = ReturnType<typeof mockWebSocketServer>;

const nextInput = async (pty: PtyServer): Promise<unknown> => {
	const message = await pty.nextMessage();
	if (typeof message === "string" || message instanceof Blob) {
		throw new Error("Expected an ArrayBuffer or typed array message");
	}
	return JSON.parse(new TextDecoder().decode(message)).data;
};

const renderConnectedTerminal = async () => {
	const pty = mockWebSocketServer(
		`/api/v2/workspaceagents/${MockWorkspaceAgent.id}/pty`,
	);
	render(
		<WorkspaceTerminal
			agentId={MockWorkspaceAgent.id}
			reconnectionToken="key-bar-test-reconnection-token"
			sessionId="key-bar-test-session"
		/>,
	);
	// The first message after connecting is the terminal size.
	await pty.nextMessage();
	await screen.findByRole("group", { name: "Terminal keys" });
	return pty;
};

describe("WorkspaceTerminal key bar on a touch device", () => {
	it("sends Esc", async () => {
		const user = userEvent.setup();
		const pty = await renderConnectedTerminal();

		await user.click(screen.getByRole("button", { name: "Esc" }));

		expect(await nextInput(pty)).toBe("\x1b");
	});

	it("applies a latched Ctrl to the next typed character, then clears it", async () => {
		const user = userEvent.setup();
		const pty = await renderConnectedTerminal();
		const input = screen.getByRole("textbox", { name: "Terminal input" });
		await user.click(input);

		await user.click(screen.getByRole("button", { name: "Ctrl" }));
		expect(input).toHaveFocus();

		await user.keyboard("cc");

		expect(await nextInput(pty)).toBe("\x03");
		expect(await nextInput(pty)).toBe("c");
	});

	it("sends Shift+Tab", async () => {
		const user = userEvent.setup();
		const pty = await renderConnectedTerminal();

		await user.click(screen.getByRole("button", { name: "Shift" }));
		await user.click(screen.getByRole("button", { name: "Tab" }));

		expect(await nextInput(pty)).toBe("\x1b[Z");
	});

	it("sends application cursor key arrows after the program enables them", async () => {
		const user = userEvent.setup();
		const pty = await renderConnectedTerminal();
		const upArrow = screen.getByRole("button", { name: "Up arrow" });

		await user.click(upArrow);
		expect(await nextInput(pty)).toBe("\x1b[A");

		pty.send(new TextEncoder().encode("\x1b[?1happlication mode").buffer);
		await screen.findByText("application mode");
		await user.click(upArrow);
		expect(await nextInput(pty)).toBe("\x1bOA");
	});
});
