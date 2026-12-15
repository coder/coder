import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as apiModule from "#/api/api";
import { API } from "#/api/api";
import {
	type AppPreviewSignInRequest,
	type AppPreviewSignInResponse,
	type AppPreviewWatchEvent,
	PreviewWatchUnavailableCloseCode,
} from "#/api/typesGenerated";
import { getPreferredProxy, ProxyContext } from "#/contexts/ProxyContext";
import {
	MockPreviewAddressResponse,
	MockPreviewSignInResponse,
} from "#/testHelpers/chatEntities";
import { MockHealthyWildWorkspaceProxy } from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import {
	createMockWebSocket,
	type MockWebSocketServer,
} from "#/testHelpers/websockets";
import { OneWayWebSocket } from "#/utils/OneWayWebSocket";
import { PreviewFrame } from "./PreviewFrame";
import { WatchedPreviewFrame } from "./WatchedPreviewFrame";

const workspaceId = "workspace-1";
const mockPreviewRequest: Omit<AppPreviewSignInRequest, "region_id"> = {
	agent_name: "main",
	preview_slug: "preview--3000",
	url_path: "/docs",
};

const { origin } = MockPreviewAddressResponse;
const signInNeeded = "coder-preview-sign-in-needed";

const renderWithProviders = (ui: React.ReactElement) => {
	const queryClient = createTestQueryClient();
	const wrapper = ({ children }: React.PropsWithChildren) => (
		<QueryClientProvider client={queryClient}>
			<ProxyContext
				value={{
					proxy: getPreferredProxy(
						[MockHealthyWildWorkspaceProxy],
						MockHealthyWildWorkspaceProxy,
					),
					proxies: [MockHealthyWildWorkspaceProxy],
					proxyLatencies: {},
					latenciesLoaded: true,
					isLoading: false,
					isFetched: true,
					setProxy: vi.fn(),
					clearProxy: vi.fn(),
					refetchProxyLatencies: () => new Date(),
				}}
			>
				{children}
			</ProxyContext>
		</QueryClientProvider>
	);
	return render(ui, { wrapper });
};

const renderPreviewFrame = (title: string) =>
	renderWithProviders(
		<PreviewFrame
			workspaceId={workspaceId}
			preview={mockPreviewRequest}
			title={title}
			restrictSandbox={false}
		/>,
	);

const watchedFrame = ({
	visible = true,
	reloadCount = 0,
	restrictSandbox = false,
}: {
	visible?: boolean;
	reloadCount?: number;
	restrictSandbox?: boolean;
} = {}) => (
	<WatchedPreviewFrame
		workspaceId={workspaceId}
		preview={mockPreviewRequest}
		title="Docs site"
		visible={visible}
		restrictSandbox={restrictSandbox}
		reloadCount={reloadCount}
	/>
);

// servers holds the server end of each watch connection, oldest first.
const renderWatchedFrame = () => {
	vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
		MockPreviewAddressResponse,
	);
	const servers: MockWebSocketServer[] = [];
	vi.spyOn(apiModule, "watchAppPreview").mockImplementation(
		() =>
			new OneWayWebSocket({
				apiRoute: "/api/experimental/watch",
				websocketInit: (url) => {
					const [socket, server] = createMockWebSocket(url);
					servers.push(server);
					return socket;
				},
			}),
	);
	return { servers, ...renderWithProviders(watchedFrame()) };
};

const sendEvent = (server: MockWebSocketServer, event: AppPreviewWatchEvent) =>
	act(() =>
		server.publishMessage(
			new MessageEvent("message", { data: JSON.stringify(event) }),
		),
	);

const closeWith = (server: MockWebSocketServer, code: number) =>
	act(() => server.publishClose(new CloseEvent("close", { code })));

// The wrapper is a generated document, not part of the rendered page, so it
// can only be inspected by parsing it.
const parseWrapper = (frame: HTMLElement) =>
	new DOMParser().parseFromString(
		frame.getAttribute("srcdoc") ?? "",
		"text/html",
	);

const innerFrameSrc = (frame: HTMLElement) =>
	parseWrapper(frame).querySelector("iframe")?.getAttribute("src");

// jsdom does not load srcdoc, so the test adds the wrapper's preview frame
// itself. Its window is the one the preview host's page posts from.
const previewWindow = (frame: HTMLElement): Window => {
	const wrapper = (frame as HTMLIFrameElement).contentDocument;
	if (!wrapper) {
		throw new Error("the frame has no document");
	}
	const inner = wrapper.body.appendChild(wrapper.createElement("iframe"));
	if (!inner.contentWindow) {
		throw new Error("the preview frame has no window");
	}
	return inner.contentWindow;
};

const post = (data: unknown, messageOrigin: string, source: Window) =>
	window.dispatchEvent(
		new MessageEvent("message", { data, origin: messageOrigin, source }),
	);

// A sign-in request starts after a few promise turns, so a check that none
// started waits for them first.
const settle = () =>
	act(() => new Promise<void>((resolve) => setTimeout(resolve, 0)));

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe("PreviewFrame", () => {
	it("loads the preview's address through the selected proxy without signing in, framing only its origin in the server's sandbox", async () => {
		const address: AppPreviewSignInResponse = {
			...MockPreviewAddressResponse,
			url: `${origin}/docs?a="1"&b=<x>`,
		};
		const title = '"><script>document.title="x"</script>';
		const getAddress = vi
			.spyOn(API.experimental, "getPreviewAddress")
			.mockResolvedValue(address);
		const signIn = vi.spyOn(API.experimental, "signInToPreview");
		renderPreviewFrame(title);

		const frame = await screen.findByTitle(title);
		const wrapper = parseWrapper(frame);
		const innerFrames = wrapper.querySelectorAll("iframe");

		expect(getAddress).toHaveBeenCalledWith(workspaceId, {
			...mockPreviewRequest,
			region_id: MockHealthyWildWorkspaceProxy.id,
		});
		expect(signIn).not.toHaveBeenCalled();
		expect(frame.getAttribute("sandbox")).toBe(address.sandbox);
		expect(
			wrapper
				.querySelector('meta[http-equiv="Content-Security-Policy"]')
				?.getAttribute("content"),
		).toBe(
			`default-src 'none'; style-src 'unsafe-inline'; frame-src ${origin}`,
		);
		expect(wrapper.querySelectorAll("script")).toHaveLength(0);
		expect(innerFrames).toHaveLength(1);
		expect(innerFrames[0].getAttribute("src")).toBe(address.url);
		expect(innerFrames[0].getAttribute("title")).toBe(title);
		expect(innerFrames[0].getAttribute("referrerpolicy")).toBe("no-referrer");
	});

	it("signs in once when the preview's own page says it is signed out", async () => {
		vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
			MockPreviewAddressResponse,
		);
		const signIn = vi
			.spyOn(API.experimental, "signInToPreview")
			.mockResolvedValue(MockPreviewSignInResponse);
		renderPreviewFrame("Docs site");
		const frame = await screen.findByTitle("Docs site");
		const preview = previewWindow(frame);

		// Only the preview's window on the preview's origin may ask.
		post(signInNeeded, "https://other.example.com", preview);
		post(signInNeeded, origin, window);
		post("something else", origin, preview);
		await settle();
		expect(signIn).not.toHaveBeenCalled();

		post(signInNeeded, origin, preview);
		post(signInNeeded, origin, preview);
		await waitFor(() =>
			expect(innerFrameSrc(screen.getByTitle("Docs site"))).toBe(
				MockPreviewSignInResponse.url,
			),
		);
		expect(signIn).toHaveBeenCalledTimes(1);
		expect(signIn).toHaveBeenCalledWith(workspaceId, {
			...mockPreviewRequest,
			region_id: MockHealthyWildWorkspaceProxy.id,
		});

		// Once per mount: the signed-in frame asking again changes nothing.
		post(signInNeeded, origin, previewWindow(screen.getByTitle("Docs site")));
		await settle();
		expect(signIn).toHaveBeenCalledTimes(1);
	});

	it("reloads at the address without signing in", async () => {
		vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
			MockPreviewAddressResponse,
		);
		const signIn = vi
			.spyOn(API.experimental, "signInToPreview")
			.mockResolvedValue(MockPreviewSignInResponse);
		renderPreviewFrame("Docs site");
		post(
			signInNeeded,
			origin,
			previewWindow(await screen.findByTitle("Docs site")),
		);
		await waitFor(() =>
			expect(innerFrameSrc(screen.getByTitle("Docs site"))).toBe(
				MockPreviewSignInResponse.url,
			),
		);

		await userEvent.click(
			screen.getByRole("button", { name: "Reload preview" }),
		);

		expect(innerFrameSrc(screen.getByTitle("Docs site"))).toBe(
			MockPreviewAddressResponse.url,
		);
		await settle();
		expect(signIn).toHaveBeenCalledTimes(1);
	});

	it("reloads after the address request fails", async () => {
		const getAddress = vi
			.spyOn(API.experimental, "getPreviewAddress")
			.mockRejectedValueOnce(new Error("address failed"))
			.mockResolvedValue(MockPreviewAddressResponse);
		renderPreviewFrame("Docs site");
		await screen.findByRole("alert");

		await userEvent.click(
			screen.getByRole("button", { name: "Reload preview" }),
		);

		expect(innerFrameSrc(await screen.findByTitle("Docs site"))).toBe(
			MockPreviewAddressResponse.url,
		);
		expect(getAddress).toHaveBeenCalledTimes(2);
	});

	it("signs in again on reload after sign-in fails", async () => {
		vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue(
			MockPreviewAddressResponse,
		);
		const signIn = vi
			.spyOn(API.experimental, "signInToPreview")
			.mockRejectedValueOnce(new Error("sign-in failed"))
			.mockResolvedValue(MockPreviewSignInResponse);
		renderPreviewFrame("Docs site");
		post(
			signInNeeded,
			origin,
			previewWindow(await screen.findByTitle("Docs site")),
		);
		await screen.findByRole("alert");

		await userEvent.click(
			screen.getByRole("button", { name: "Reload preview" }),
		);
		post(
			signInNeeded,
			origin,
			previewWindow(await screen.findByTitle("Docs site")),
		);

		await waitFor(() =>
			expect(innerFrameSrc(screen.getByTitle("Docs site"))).toBe(
				MockPreviewSignInResponse.url,
			),
		);
		expect(signIn).toHaveBeenCalledTimes(2);
	});
});

describe("WatchedPreviewFrame", () => {
	it("limits automatic previews to approved server permissions through sign-in", async () => {
		const restricted = MockPreviewAddressResponse.sandbox;
		const sandbox = `${restricted} allow-downloads allow-modals allow-popups`;
		vi.spyOn(API.experimental, "getPreviewAddress").mockResolvedValue({
			...MockPreviewAddressResponse,
			sandbox,
		});
		vi.spyOn(API.experimental, "signInToPreview").mockResolvedValue({
			...MockPreviewSignInResponse,
			sandbox: "allow-scripts allow-popups allow-downloads allow-modals",
		});
		const { rerender } = renderWithProviders(
			watchedFrame({ visible: false, restrictSandbox: true }),
		);
		const frame = await screen.findByTitle("Docs site");
		expect(frame.getAttribute("sandbox")).toBe(restricted);
		post(signInNeeded, origin, previewWindow(frame));
		await waitFor(() =>
			expect(innerFrameSrc(screen.getByTitle("Docs site"))).toBe(
				MockPreviewSignInResponse.url,
			),
		);
		const signedIn = screen.getByTitle("Docs site");
		expect(signedIn.getAttribute("sandbox")).toBe("allow-scripts");

		rerender(watchedFrame({ visible: false }));
		const reopened = screen.getByTitle("Docs site");
		expect(reopened).not.toBe(signedIn);
		expect(reopened.getAttribute("sandbox")).toBe(sandbox);
	});

	it("reloads only on a changed revision, retries disconnects, and stops while unavailable until reopened", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const { servers, rerender } = renderWatchedFrame();
		const initialFrame = await screen.findByTitle("Docs site");
		expect(screen.queryByRole("switch")).toBeNull();

		// A watch that fails before its first revision still shows the switch.
		closeWith(servers[0], 1006);
		expect(
			screen.getByRole("switch", { name: "Auto-refresh (reconnecting)" }),
		).toBeChecked();
		act(() => vi.advanceTimersByTime(1500));
		sendEvent(servers[1], { revision: "rev-1" });
		expect(screen.getByRole("switch", { name: "Auto-refresh" })).toBeChecked();
		expect(screen.getByTitle("Docs site")).toBe(initialFrame);

		closeWith(servers[1], 1006);
		expect(
			screen.getByRole("switch", { name: "Auto-refresh (reconnecting)" }),
		).toBeChecked();
		act(() => vi.advanceTimersByTime(3000));
		sendEvent(servers[2], { revision: "rev-1" });
		expect(screen.getByRole("switch", { name: "Auto-refresh" })).toBeChecked();
		expect(screen.getByTitle("Docs site")).toBe(initialFrame);

		sendEvent(servers[2], { revision: "rev-2" });
		expect(screen.getByTitle("Docs site")).not.toBe(initialFrame);

		closeWith(servers[2], PreviewWatchUnavailableCloseCode);
		act(() => vi.advanceTimersByTime(15_000));
		expect(servers).toHaveLength(3);
		expect(screen.queryByRole("switch")).toBeNull();

		// Reopening watches again; a preview that can't be watched shows no switch.
		rerender(watchedFrame({ reloadCount: 1 }));
		closeWith(servers[3], PreviewWatchUnavailableCloseCode);
		act(() => vi.advanceTimersByTime(15_000));
		expect(servers).toHaveLength(4);
		expect(screen.queryByRole("switch")).toBeNull();
	});

	it("pauses while hidden or off, and keeps the toggle and the next edit across reopens", async () => {
		const { servers, rerender } = renderWatchedFrame();
		const initialFrame = await screen.findByTitle("Docs site");
		sendEvent(servers[0], { revision: "rev-1" });

		rerender(watchedFrame({ visible: false }));
		expect(servers[0].isConnectionOpen).toBe(false);
		rerender(watchedFrame());
		sendEvent(servers[1], { revision: "rev-2", truncated: true });
		const returnedFrame = screen.getByTitle("Docs site");
		expect(returnedFrame).not.toBe(initialFrame);

		const toggle = screen.getByRole("switch", {
			name: "Auto-refresh (partial)",
		});
		expect(screen.getByTitle(/watch limit/)).toContainElement(toggle);
		await userEvent.click(toggle);
		expect(servers[1].isConnectionOpen).toBe(false);

		// Reopening while off reloads and refetches; an unchanged revision then
		// keeps the frame.
		rerender(watchedFrame({ reloadCount: 1 }));
		const reopenedFrame = screen.getByTitle("Docs site");
		expect(reopenedFrame).not.toBe(returnedFrame);
		await waitFor(() =>
			expect(API.experimental.getPreviewAddress).toHaveBeenCalledTimes(2),
		);
		expect(screen.getByRole("switch")).not.toBeChecked();
		await userEvent.click(screen.getByRole("switch"));
		sendEvent(servers[2], { revision: "rev-2" });
		expect(screen.getByTitle("Docs site")).toBe(reopenedFrame);
		sendEvent(servers[2], { revision: "rev-4" });
		const editedFrame = screen.getByTitle("Docs site");
		expect(editedFrame).not.toBe(reopenedFrame);

		// Reopening while connected keeps the socket and the next edit.
		rerender(watchedFrame({ reloadCount: 2 }));
		const reopenedAgainFrame = screen.getByTitle("Docs site");
		expect(reopenedAgainFrame).not.toBe(editedFrame);
		sendEvent(servers[2], { revision: "rev-5" });
		expect(servers).toHaveLength(3);
		const editedAgainFrame = screen.getByTitle("Docs site");
		expect(editedAgainFrame).not.toBe(reopenedAgainFrame);

		// An edit made while hidden after a reopen still reloads on return.
		rerender(watchedFrame({ reloadCount: 3 }));
		const reopenedThirdFrame = screen.getByTitle("Docs site");
		rerender(watchedFrame({ visible: false, reloadCount: 3 }));
		rerender(watchedFrame({ reloadCount: 3 }));
		sendEvent(servers[3], { revision: "rev-6" });
		expect(screen.getByTitle("Docs site")).not.toBe(reopenedThirdFrame);
	});
});
