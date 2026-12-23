import { render, screen, waitFor } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { Terminal } from "ghostty-web";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MockWorkspaceAgent } from "#/testHelpers/entities";
import {
	mockWebSocketServer,
	parseJSONMessage,
} from "#/testHelpers/websocketServer";
import { loadGhostty } from "./ghosttyEmulator";
import { WorkspaceTerminal } from "./WorkspaceTerminal";

vi.stubGlobal("jest", vi);
await import("jest-canvas-mock");

const createPtyServer = () =>
	mockWebSocketServer(`/api/v2/workspaceagents/${MockWorkspaceAgent.id}/pty`);

const sendOutput = (pty: ReturnType<typeof createPtyServer>, text: string) => {
	pty.send(new TextEncoder().encode(text).buffer);
};

const ghosttyProps = {
	agentId: MockWorkspaceAgent.id,
	reconnectionToken: "ghostty-test-reconnect-token",
	sessionId: "0123456789abcdef0123456789abcdef",
	emulator: "ghostty",
} satisfies React.ComponentProps<typeof WorkspaceTerminal>;

const renderGhosttyTerminal = (
	props: Partial<React.ComponentProps<typeof WorkspaceTerminal>> = {},
) => render(<WorkspaceTerminal {...ghosttyProps} {...props} />);

// Ghostty names both its focusable element and its hidden textarea
// "Terminal input"; the focusable element comes first.
const findGhosttyTerminal = async () =>
	(await screen.findAllByRole("textbox", { name: "Terminal input" }))[0];

const nextRender = (terminal: Terminal) =>
	new Promise<void>((resolve) => {
		const subscription = terminal.onRender(() => {
			subscription.dispose();
			resolve();
		});
	});

// Renders Ghostty, prints `text` on the first row, and drag-selects it.
const dragSelectOutput = async (user: UserEvent, text: string) => {
	const open = vi.spyOn(Terminal.prototype, "open");
	const pty = createPtyServer();
	const initialResize = pty.nextMessage();
	const onContentReady = vi.fn();
	renderGhosttyTerminal({ onContentReady });
	await initialResize;
	sendOutput(pty, text);
	await waitFor(() => expect(onContentReady).toHaveBeenCalled());
	const [terminal] = open.mock.contexts;
	if (!(terminal instanceof Terminal) || !terminal.renderer) {
		throw new Error("Ghostty terminal was not opened");
	}
	const target = terminal.renderer.getCanvas();
	const { width, height } = terminal.renderer.getMetrics();
	const clientY = height / 2;
	await user.pointer([
		{ target, keys: "[MouseLeft>]", coords: { clientX: 0, clientY } },
		{ target, coords: { clientX: (text.length + 1) * width, clientY } },
		{ target, keys: "[/MouseLeft]" },
	]);
	return { pty, target };
};

describe("WorkspaceTerminal with Ghostty", () => {
	beforeEach(() => {
		vi.stubGlobal("jest", vi);
	});

	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it("sends shift+enter as an escaped carriage return", async () => {
		const user = userEvent.setup();
		const pty = createPtyServer();
		const initialResize = pty.nextMessage();
		renderGhosttyTerminal();
		await initialResize;

		const shiftEnter = pty.nextMessage();
		const following = pty.nextMessage();
		await user.type(await findGhosttyTerminal(), "{Shift>}{Enter}{/Shift}a");

		expect(parseJSONMessage(await shiftEnter)).toEqual({ data: "\x1b\r" });
		// Ghostty must not also encode the Enter it was told to skip.
		expect(parseJSONMessage(await following)).toEqual({ data: "a" });
	});

	it("lets Tab move focus out while there is no session", async () => {
		const user = userEvent.setup();
		render(
			<>
				<WorkspaceTerminal
					{...ghosttyProps}
					errorMessage="Unable to fetch workspace agent"
				/>
				<button type="button">Retry</button>
			</>,
		);
		const terminal = await findGhosttyTerminal();
		await waitFor(() => expect(terminal).toHaveFocus());

		await user.tab();

		expect(screen.getByRole("button", { name: "Retry" })).toHaveFocus();
	});

	it("copies OSC 52 clipboard writes to the clipboard", async () => {
		// userEvent.setup() installs a clipboard stub on navigator.
		userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();
		const pty = createPtyServer();
		const initialResize = pty.nextMessage();
		renderGhosttyTerminal();
		await initialResize;

		sendOutput(pty, `\x1b]52;c;${btoa("Coder is Cool")}\x07`);

		await waitFor(() => {
			expect(writeText).toHaveBeenCalledWith("Coder is Cool");
		});
	});

	it("copies a drag selection to the clipboard once", async () => {
		vi.stubGlobal("isSecureContext", true);
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();

		await dragSelectOutput(user, "selection");

		expect(writeText).toHaveBeenCalledExactlyOnceWith("selection");
	});

	it("pastes a drag selection on HTTP pages from Coder's local copy", async () => {
		vi.stubGlobal("isSecureContext", false);
		const user = userEvent.setup();
		const { pty, target } = await dragSelectOutput(user, "selection");

		await user.pointer({ keys: "[MouseRight]", target });
		const paste = pty.nextMessage();
		await user.click(await screen.findByRole("menuitem", { name: "Paste" }));

		expect(parseJSONMessage(await paste)).toEqual({ data: "selection" });
	});

	it("opens links with a plain click", async () => {
		const user = userEvent.setup();
		const onOpenLink = vi.fn();
		const pty = createPtyServer();
		const initialResize = pty.nextMessage();
		renderGhosttyTerminal({ onOpenLink });
		await initialResize;
		sendOutput(pty, "https://example.com/docs");

		await user.pointer({
			keys: "[MouseLeft]",
			target: await findGhosttyTerminal(),
			coords: { clientX: 1, clientY: 1 },
		});

		await waitFor(() => {
			expect(onOpenLink).toHaveBeenCalledExactlyOnceWith(
				"https://example.com/docs",
			);
		});
	});

	it("reports content ready once the first output paints", async () => {
		const open = vi.spyOn(Terminal.prototype, "open");
		const onContentReady = vi.fn();
		const pty = createPtyServer();
		const initialResize = pty.nextMessage();
		renderGhosttyTerminal({ onContentReady });
		await initialResize;
		const [terminal] = open.mock.contexts;
		if (!(terminal instanceof Terminal)) {
			throw new Error("Ghostty terminal was not opened");
		}

		// A repaint without output, like the one after a late font load,
		// must not count as content.
		const repainted = nextRender(terminal);
		terminal.remeasureFont();
		await repainted;
		expect(onContentReady).not.toHaveBeenCalled();

		sendOutput(pty, "ready\r\n");

		await waitFor(() => {
			expect(onContentReady).toHaveBeenCalledOnce();
		});
	});

	it("connects when settings arrive after the loading terminal opens", async () => {
		const user = userEvent.setup();
		const pty = createPtyServer();
		const initialResize = pty.nextMessage();
		const { rerender } = renderGhosttyTerminal({ loading: true });
		await findGhosttyTerminal();

		rerender(
			<WorkspaceTerminal
				{...ghosttyProps}
				renderer="canvas"
				terminalFontSize={18}
			/>,
		);
		await initialResize;
		const input = pty.nextMessage();
		await user.type(await findGhosttyTerminal(), "a");
		expect(parseJSONMessage(await input)).toEqual({ data: "a" });
	});

	it("does not open a terminal after unmounting while Ghostty loads", async () => {
		const open = vi.spyOn(Terminal.prototype, "open");
		const { unmount } = renderGhosttyTerminal();
		unmount();

		// The terminal's handler for the shared load runs before this resumes.
		await loadGhostty();

		expect(open).not.toHaveBeenCalled();
	});
});
