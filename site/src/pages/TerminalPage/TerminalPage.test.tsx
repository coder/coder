import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Terminal } from "@xterm/xterm";
import { HttpResponse, http, ws } from "msw";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API, type DeploymentConfig } from "#/api/api";
import type { Workspace, WorkspaceApp } from "#/api/typesGenerated";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockDeploymentConfig,
	MockUserOwner,
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceApp,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import {
	mockWebSocketServer,
	parseJSONMessage,
} from "#/testHelpers/websocketServer";
import { isFramed } from "#/utils/frame";
import { generateUUID } from "#/utils/random";
import TerminalPage from "./TerminalPage";

const { mockSessionId } = vi.hoisted(() => ({
	mockSessionId: "0123456789abcdef0123456789abcdef",
}));

vi.mock("#/utils/random", () => ({
	generateUUID: vi.fn(() => "terminal-page-test-reconnect-token"),
	generateConnectionSessionId: () => mockSessionId,
}));
vi.mock("#/utils/frame", () => ({ isFramed: vi.fn(() => false) }));
vi.stubGlobal("jest", vi);
await import("jest-canvas-mock");

Object.defineProperty(window, "matchMedia", {
	writable: true,
	value: vi.fn().mockImplementation((query: string) => ({
		matches: false,
		media: query,
		onchange: null,
		addListener: vi.fn(),
		removeListener: vi.fn(),
		addEventListener: vi.fn(),
		removeEventListener: vi.fn(),
		dispatchEvent: vi.fn(),
	})),
});

const createWorkspaceTerminalWebSocket = () => {
	return mockWebSocketServer(
		`/api/v2/workspaceagents/${MockWorkspaceAgent.id}/pty`,
	);
};

// Sends terminal output the way the PTY does, as binary messages.
const sendOutput = (
	ws: ReturnType<typeof createWorkspaceTerminalWebSocket>,
	text: string,
) => {
	ws.send(new TextEncoder().encode(text).buffer);
};

// Renders the terminal page and waits for the terminal to finish
// initializing (i.e. the WebSocket connection is established). Do not
// use this for tests where the terminal stays in loading state, such
// as when a command confirmation dialog is blocking the connection.
const renderTerminal = async (
	route = `/${MockUserOwner.username}/${MockWorkspace.name}/terminal`,
) => {
	const utils = renderWithAuth(<TerminalPage />, {
		route,
		path: "/:username/:workspace/terminal",
	});
	await waitFor(() => {
		// To avoid 'act' errors during testing, we ensure the component is
		// completely rendered without any outstanding state updates. This is
		// accomplished by incorporating a 'data-status' attribute into the
		// component. We then observe this attribute for any changes, as we cannot
		// rely on other screen elements to indicate completion.
		const wrapper =
			utils.container.querySelector<HTMLDivElement>("[data-status]")!;
		expect(wrapper.dataset.status).not.toBe("initializing");
	});
	return utils;
};

// Renders the terminal page without waiting for the terminal to leave
// the "initializing" state. Use this for tests where a confirmation
// dialog keeps the terminal in loading state until the user acts.
const renderTerminalRaw = (
	route = `/${MockUserOwner.username}/${MockWorkspace.name}/terminal`,
) => {
	return renderWithAuth(<TerminalPage />, {
		route,
		path: "/:username/:workspace/terminal",
	});
};

// Overrides the workspace response so the agent has a single app.
const mockAgentApp = (app: Partial<WorkspaceApp>) => {
	const workspaceWithApp: Workspace = {
		...MockWorkspace,
		latest_build: {
			...MockWorkspace.latest_build,
			resources: [
				{
					...MockWorkspace.latest_build.resources[0],
					agents: [
						{
							...MockWorkspaceAgent,
							apps: [{ ...MockWorkspaceApp, ...app }],
						},
					],
				},
			],
		},
	};
	server.use(
		http.get("/api/v2/users/:userId/workspace/:workspaceName", () => {
			return HttpResponse.json(workspaceWithApp);
		}),
	);
};

const expectTerminalText = (container: HTMLElement, text: string) => {
	return waitFor(
		() => {
			const elements = container.getElementsByClassName("xterm-rows");
			if (elements.length === 0) {
				throw new Error("no xterm-rows");
			}
			const row = elements[0] as HTMLDivElement;
			if (!row.textContent) {
				throw new Error("no text content");
			}
			expect(row.textContent).toContain(text);
		},
		{ timeout: 5_000 },
	);
};

describe("TerminalPage", () => {
	afterEach(async () => {
		vi.useRealTimers();
		vi.restoreAllMocks();
		vi.mocked(isFramed).mockReturnValue(false);
	});

	it("opens only once after deployment settings arrive", async () => {
		const config = createDeferred<DeploymentConfig>();
		const load = vi
			.spyOn(API, "getDeploymentConfig")
			.mockReturnValue(config.promise);
		const open = vi.spyOn(Terminal.prototype, "open");
		const initialResize = createWorkspaceTerminalWebSocket().nextMessage();
		renderTerminalRaw();
		await waitFor(() => expect(load).toHaveBeenCalled());
		expect(open).not.toHaveBeenCalled();

		config.resolve(MockDeploymentConfig);
		await initialResize;
		expect(open).toHaveBeenCalledOnce();
	});

	it("loads the right workspace data", async () => {
		vi.spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(
			MockWorkspace,
		);
		createWorkspaceTerminalWebSocket();
		await renderTerminal(
			`/${MockUserOwner.username}/${MockWorkspace.name}/terminal`,
		);
		await waitFor(() => {
			expect(API.getWorkspaceByOwnerAndName).toHaveBeenCalledWith(
				MockUserOwner.username,
				MockWorkspace.name,
				{ include_deleted: true },
			);
		});
	});

	it("shows an error if fetching workspace fails", async () => {
		server.use(
			http.get("/api/v2/users/:userId/workspace/:workspaceName", () => {
				return HttpResponse.json({ id: "workspace-id" }, { status: 500 });
			}),
		);

		const { container } = await renderTerminal();

		await expectTerminalText(container, "Unable to fetch workspace: ");
	});

	it("shows reconnect message when websocket fails", async () => {
		server.use(
			ws
				.link(
					`ws://${location.host}/api/v2/workspaceagents/${MockWorkspaceAgent.id}/pty`,
				)
				.addEventListener("connection", ({ client }) => {
					client.close(1011, "internal error");
				}),
		);

		const { container } = await renderTerminal();

		await waitFor(() => {
			expect(container.textContent).toContain("Trying to connect...");
		});
	});

	it("renders data from the backend", async () => {
		const ws = createWorkspaceTerminalWebSocket();
		const text = "something to render";

		const { container } = await renderTerminal();
		sendOutput(ws, text);

		await expectTerminalText(container, text);
	});

	// Ideally we could just pass the correct size in the web socket URL without
	// having to resize separately afterward (and then we could delete also this
	// test), but we need the initial resize message to have something to wait for
	// in the other tests since ws.connected appears to pause React updates.  So
	// for now the initial resize message (and this test) are here to stay.
	it("resizes on connect", async () => {
		const ws = createWorkspaceTerminalWebSocket();
		const resizeMessage = ws.nextMessage();

		await renderTerminal();

		const msg = await resizeMessage;
		const req = JSON.parse(new TextDecoder().decode(msg as Uint8Array));
		expect(req.height).toBeGreaterThan(0);
		expect(req.width).toBeGreaterThan(0);
	});

	it("supports workspace.agent syntax", async () => {
		const ws = createWorkspaceTerminalWebSocket();
		const text = "something to render";

		const { container } = await renderTerminal(
			`/some-user/${MockWorkspace.name}.${MockWorkspaceAgent.name}/terminal`,
		);

		sendOutput(ws, text);
		await expectTerminalText(container, text);
	});

	it("supports shift+enter", async () => {
		const ws = createWorkspaceTerminalWebSocket();
		const initialResizeMessage = ws.nextMessage();

		const { container } = await renderTerminal();
		await initialResizeMessage;

		const msg = ws.nextMessage();
		const terminal = container.getElementsByClassName("xterm");
		await userEvent.type(terminal[0], "{Shift>}{Enter}{/Shift}");
		const req = JSON.parse(new TextDecoder().decode((await msg) as Uint8Array));
		expect(req.data).toBe("\x1b\r");
	});

	it("lets Tab through to the browser only without a live session", async () => {
		const ws = createWorkspaceTerminalWebSocket();
		const initialResizeMessage = ws.nextMessage();
		await renderTerminal();
		await initialResizeMessage;
		const input = screen.getByRole("textbox", { name: "Terminal input" });
		// user-event sends Tab without a keyCode, which xterm ignores. Returns
		// false when the terminal prevents the browser's focus move.
		const pressTab = () =>
			fireEvent.keyDown(input, { key: "Tab", code: "Tab", keyCode: 9 });

		const msg = ws.nextMessage();
		expect(pressTab()).toBe(false);
		const data = await msg;
		if (typeof data === "string" || data instanceof Blob) {
			throw new Error("Expected a binary PTY message");
		}
		const req = JSON.parse(new TextDecoder().decode(data));
		expect(req.data).toBe("\t");

		(await ws.connection()).close(4000, "0");
		await screen.findByRole("button", { name: "Restart" });
		expect(pressTab()).toBe(true);
	});

	it("rebuilds the glyph cache when a font finishes loading", async () => {
		createWorkspaceTerminalWebSocket();
		const { unmount } = await renderTerminal();
		const clearTextureAtlas = vi.spyOn(Terminal.prototype, "clearTextureAtlas");

		document.fonts.dispatchEvent(new Event("loadingdone"));
		expect(clearTextureAtlas).toHaveBeenCalledOnce();

		unmount();
		document.fonts.dispatchEvent(new Event("loadingdone"));
		expect(clearTextureAtlas).toHaveBeenCalledOnce();
	});

	it("falls back to xterm when the ghostty-web experiment cannot load Ghostty", async () => {
		vi.spyOn(console, "error").mockImplementation(() => {});
		// A CSP without 'wasm-unsafe-eval' rejects compilation like this.
		const compile = vi
			.spyOn(WebAssembly, "compile")
			.mockRejectedValue(new WebAssembly.CompileError("blocked by CSP"));
		const openXterm = vi.spyOn(Terminal.prototype, "open");
		server.use(
			http.get("/api/v2/experiments", () => HttpResponse.json(["ghostty-web"])),
		);
		const ws = createWorkspaceTerminalWebSocket();
		const initialResize = ws.nextMessage();

		await renderTerminal();

		expect(parseJSONMessage(await initialResize)).toEqual({
			height: expect.any(Number),
			width: expect.any(Number),
		});
		const input = ws.nextMessage();
		await userEvent.type(
			screen.getByRole("textbox", { name: "Terminal input" }),
			"a",
		);
		expect(parseJSONMessage(await input)).toEqual({ data: "a" });
		expect(compile).toHaveBeenCalled();
		expect(openXterm).toHaveBeenCalledOnce();
	});

	it("shows confirmation dialog when command param is present", async () => {
		renderTerminalRaw(
			`/${MockUserOwner.username}/${MockWorkspace.name}/terminal?command=echo+hello`,
		);
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("echo hello");
		expect(
			screen.getByRole("button", { name: "Run command" }),
		).toBeInTheDocument();
	});

	it("does not show confirmation dialog when no command param", async () => {
		createWorkspaceTerminalWebSocket();
		await renderTerminal();
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("executes command after confirmation", async () => {
		const ws = createWorkspaceTerminalWebSocket();
		renderTerminalRaw(
			`/${MockUserOwner.username}/${MockWorkspace.name}/terminal?command=echo+hello`,
		);
		await userEvent.click(
			await screen.findByRole("button", { name: "Run command" }),
		);
		await waitFor(() =>
			expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
		);
		// Verify the websocket connected and received a resize message.
		const msg = await ws.nextMessage();
		const resizeReq = JSON.parse(new TextDecoder().decode(msg as Uint8Array));
		expect(resizeReq.height).toBeGreaterThan(0);
		expect(resizeReq.width).toBeGreaterThan(0);
	});

	it("stops at process exit and confirms the command again on restart", async () => {
		const ws = createWorkspaceTerminalWebSocket();
		renderTerminalRaw(
			`/${MockUserOwner.username}/${MockWorkspace.name}/terminal?command=echo+hello`,
		);
		await userEvent.click(
			await screen.findByRole("button", { name: "Run command" }),
		);
		const connection = await ws.connection();

		const webSocketSpy = vi.spyOn(window, "WebSocket");
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		connection.close(4000, "0");
		// Past websocket-ts's longest retry backoff.
		await vi.advanceTimersByTimeAsync(70_000);
		vi.useRealTimers();
		expect(webSocketSpy).not.toHaveBeenCalled();
		webSocketSpy.mockRestore();

		const restartButton = await screen.findByRole("button", {
			name: "Restart",
		});
		const restartedToken = "terminal-page-test-restarted-token";
		vi.mocked(generateUUID).mockReturnValueOnce(restartedToken);
		await userEvent.click(restartButton);
		await userEvent.click(
			await screen.findByRole("button", { name: "Run command" }),
		);
		const restarted = await ws.connection(1);
		expect(restarted.url.searchParams.get("reconnect")).toBe(restartedToken);
	});

	it("ignores the command param when framed", async () => {
		vi.mocked(isFramed).mockReturnValue(true);
		const ws = createWorkspaceTerminalWebSocket();
		await renderTerminal(
			`/${MockUserOwner.username}/${MockWorkspace.name}/terminal?command=echo+hello`,
		);
		const connection = await ws.connection();
		expect(connection.url.searchParams.get("command")).toBeNull();
	});

	it("closes window on cancel", async () => {
		const closeSpy = vi.spyOn(window, "close").mockImplementation(() => {});
		renderTerminalRaw(
			`/${MockUserOwner.username}/${MockWorkspace.name}/terminal?command=echo+hello`,
		);
		await userEvent.click(
			await screen.findByRole("button", { name: "Cancel" }),
		);
		expect(closeSpy).toHaveBeenCalled();
	});

	describe("clipboard", () => {
		let writeTextMock: ReturnType<typeof vi.fn>;
		let originalClipboard: PropertyDescriptor | undefined;

		beforeEach(() => {
			originalClipboard = Object.getOwnPropertyDescriptor(
				navigator,
				"clipboard",
			);
			writeTextMock = vi.fn().mockResolvedValue(undefined);
			Object.defineProperty(navigator, "clipboard", {
				value: { writeText: writeTextMock, readText: vi.fn() },
				writable: true,
				configurable: true,
			});
		});

		afterEach(() => {
			if (originalClipboard) {
				Object.defineProperty(navigator, "clipboard", originalClipboard);
			}
		});

		it("copies to clipboard via OSC 52", async () => {
			const ws = createWorkspaceTerminalWebSocket();
			await renderTerminal();
			await ws.nextMessage();

			// OSC 52 sequence per #16577:
			// printf "\033]52;c;$(echo -n 'Coder is Cool' | base64)\a"
			const base64 = btoa("Coder is Cool");
			sendOutput(ws, `\x1b]52;c;${base64}\x07`);

			await waitFor(() => {
				expect(writeTextMock).toHaveBeenCalledWith("Coder is Cool");
			});
		});

		it("ignores OSC 52 with missing separator", async () => {
			const ws = createWorkspaceTerminalWebSocket();
			await renderTerminal();
			await ws.nextMessage();

			sendOutput(ws, "\x1b]52;no-separator\x07");

			// Give the parser time to process, then verify no clipboard write.
			await new Promise((r) => setTimeout(r, 100));
			expect(writeTextMock).not.toHaveBeenCalled();
		});

		it("ignores OSC 52 clipboard read query", async () => {
			const ws = createWorkspaceTerminalWebSocket();
			await renderTerminal();
			await ws.nextMessage();

			sendOutput(ws, "\x1b]52;c;?\x07");

			await new Promise((r) => setTimeout(r, 100));
			expect(writeTextMock).not.toHaveBeenCalled();
		});

		it("ignores OSC 52 with invalid base64", async () => {
			const ws = createWorkspaceTerminalWebSocket();
			await renderTerminal();
			await ws.nextMessage();

			sendOutput(ws, "\x1b]52;c;!!!invalid-base64!!!\x07");

			await new Promise((r) => setTimeout(r, 100));
			expect(writeTextMock).not.toHaveBeenCalled();
		});

		it("copies the selection when it changes and on ctrl+shift+c", async () => {
			const open = vi.spyOn(Terminal.prototype, "open");
			const ws = createWorkspaceTerminalWebSocket();
			await renderTerminal();
			await ws.nextMessage();
			const [terminal] = open.mock.contexts;
			if (!(terminal instanceof Terminal)) {
				throw new Error("xterm terminal was not opened");
			}

			sendOutput(ws, "selected output");
			await screen.findByText("selected output");
			terminal.select(0, 0, "selected output".length);
			expect(writeTextMock).toHaveBeenLastCalledWith("selected output");

			writeTextMock.mockClear();
			screen.getByRole("textbox", { name: "Terminal input" }).focus();
			await userEvent.keyboard("{Control>}{Shift>}C{/Shift}{/Control}");
			expect(writeTextMock).toHaveBeenCalledExactlyOnceWith("selected output");
		});
	});

	type AppCommandCase = {
		name: string;
		path: string;
		command: string | null;
	};

	it.each<AppCommandCase>([
		{
			name: "runs a trusted app command without confirmation",
			path: `${MockUserOwner.username}/${MockWorkspace.name}`,
			command: "echo trusted",
		},
		{
			name: "runs the app command for the me owner",
			path: `me/${MockWorkspace.name}`,
			command: "echo trusted",
		},
		{
			name: "runs the app command for differently cased names",
			path: `${MockUserOwner.username.toUpperCase()}/${MockWorkspace.name.toUpperCase()}`,
			command: "echo trusted",
		},
		{
			name: "ignores the app for a workspace owned by another user",
			path: `other-user/${MockWorkspace.name}`,
			command: null,
		},
		{
			name: "ignores the app for a workspace with another name",
			path: `${MockUserOwner.username}/other-workspace`,
			command: null,
		},
	])("$name", async ({ path, command }) => {
		// Give the agent an app with a command that matches the ?app= slug.
		mockAgentApp({ slug: "my-app", command: "echo trusted" });

		const ws = createWorkspaceTerminalWebSocket();
		await renderTerminal(`/${path}/terminal?app=my-app`);

		const connection = await ws.connection();
		expect(connection.url.searchParams.get("command")).toBe(command);

		// No dialog should appear.
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

		// The websocket should connect with the resolved command.
		const msg = await ws.nextMessage();
		const resizeReq = JSON.parse(new TextDecoder().decode(msg as Uint8Array));
		expect(resizeReq.height).toBeGreaterThan(0);
		expect(resizeReq.width).toBeGreaterThan(0);
	});

	describe("with static favicons like index.html's", () => {
		let staticIcons: HTMLLinkElement[];

		beforeEach(() => {
			staticIcons = [
				["alternate icon", "/favicons/favicon-dark.png"],
				["icon", "/favicons/favicon-dark.svg"],
			].map(([rel, href]) => {
				const link = document.createElement("link");
				link.rel = rel;
				link.href = href;
				link.media = "(prefers-color-scheme: light)";
				return link;
			});
			document.head.append(...staticIcons);
		});

		afterEach(() => {
			for (const link of staticIcons) {
				link.remove();
			}
		});

		it("uses the app's name and icon when opened via ?app=", async () => {
			mockAgentApp({
				slug: "my-app",
				display_name: "My App",
				icon: "/icon/my-app.svg",
				command: "top",
			});
			createWorkspaceTerminalWebSocket();
			const { unmount } = await renderTerminal(
				`/${MockUserOwner.username}/${MockWorkspace.name}/terminal?app=my-app`,
			);

			await waitFor(() => {
				expect(document.title).toBe(
					`My App - ${MockWorkspace.owner_name}/${MockWorkspace.name} - Coder`,
				);
			});
			const icons = document.head.querySelectorAll('link[rel~="icon"]');
			expect(icons).toHaveLength(1);
			expect(icons[0].getAttribute("href")).toBe("/icon/my-app.svg");

			unmount();
			expect([...document.head.querySelectorAll('link[rel~="icon"]')]).toEqual(
				staticIcons,
			);
		});

		it("keeps the default title and icon for an app without a command", async () => {
			mockAgentApp({
				slug: "my-app",
				display_name: "My App",
				icon: "/icon/my-app.svg",
			});
			createWorkspaceTerminalWebSocket();
			await renderTerminal(
				`/${MockUserOwner.username}/${MockWorkspace.name}/terminal?app=my-app`,
			);

			await waitFor(() => {
				expect(document.title).toBe(
					`Terminal - ${MockWorkspace.owner_name}/${MockWorkspace.name} - Coder`,
				);
			});
			expect([...document.head.querySelectorAll('link[rel~="icon"]')]).toEqual(
				staticIcons,
			);
		});
	});

	it("keeps the default title and icon without ?app=", async () => {
		createWorkspaceTerminalWebSocket();
		await renderTerminal();

		await waitFor(() => {
			expect(document.title).toBe(
				`Terminal - ${MockWorkspace.owner_name}/${MockWorkspace.name} - Coder`,
			);
		});
		expect(document.head.querySelector('link[rel="icon"]')).toBeNull();
	});
});
