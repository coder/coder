import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement } from "react";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { MockMCPServerConfig } from "#/testHelpers/chatEntities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { useMCPOAuthFlow } from "./useMCPOAuthFlow";

const dispatchComplete = (
	serverID: string,
	source: MessageEventSource | null,
) => {
	act(() => {
		window.dispatchEvent(
			new MessageEvent("message", {
				data: { type: "mcp-oauth2-complete", serverID },
				origin: location.origin,
				source,
			}),
		);
	});
};

// jsdom navigates a window only to a fragment of its current URL, so the
// popup starts on the provider's page.
const providerURL = "https://auth.example.com/authorize";
const authorizationURL = `${providerURL}#flow`;

// An iframe's window stands in for the popup so the hook sees a real
// Window. jsdom does not implement Window.closed, so closing defines it.
const createPopup = () => {
	const iframe = document.createElement("iframe");
	iframe.src = providerURL;
	document.body.appendChild(iframe);
	const popup = iframe.contentWindow;
	if (!popup) {
		throw new Error("iframe contentWindow unavailable");
	}
	return {
		popup,
		closePopup: () => Object.defineProperty(popup, "closed", { value: true }),
	};
};

const mockConnect = () =>
	vi
		.spyOn(API.experimental, "connectMCPServerOAuth2")
		.mockResolvedValue({ url: authorizationURL });

const renderFlow = () => {
	const onAuthComplete = vi.fn();
	const onFlowSuccess = vi.fn();
	const onStartError = vi.fn();
	const queryClient = createTestQueryClient();
	const hook = renderHook(
		() =>
			useMCPOAuthFlow({
				organizationId: "org-1",
				userId: "user-1",
				onAuthComplete,
				onFlowSuccess,
				onStartError,
			}),
		{
			wrapper: ({ children }: React.PropsWithChildren) =>
				createElement(QueryClientProvider, { client: queryClient }, children),
		},
	);
	return { ...hook, onAuthComplete, onFlowSuccess, onStartError };
};

describe("useMCPOAuthFlow", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("sends the popup to the user's sign-in and reports the initiating popup's completion", async () => {
		const { popup } = createPopup();
		const open = vi.spyOn(window, "open").mockReturnValue(popup);
		const connect = mockConnect();
		const { result, onAuthComplete, onFlowSuccess } = renderFlow();

		act(() => result.current.connect(MockMCPServerConfig));
		expect(open).toHaveBeenCalledWith(
			"about:blank",
			"_blank",
			"width=900,height=600",
		);
		expect(result.current.connectingServerId).toBe(MockMCPServerConfig.id);
		await waitFor(() => expect(popup.location.href).toBe(authorizationURL));
		expect(connect).toHaveBeenCalledWith("org-1", MockMCPServerConfig.id, {
			user_id: "user-1",
		});

		dispatchComplete(MockMCPServerConfig.id, popup);
		expect(onAuthComplete).toHaveBeenCalledWith(MockMCPServerConfig.id);
		expect(onFlowSuccess).toHaveBeenCalledWith(MockMCPServerConfig);
		expect(result.current.connectingServerId).toBeNull();
	});

	it("does not start a sign-in when the popup is blocked", async () => {
		vi.spyOn(window, "open").mockReturnValue(null);
		const connect = mockConnect();
		const { result } = renderFlow();

		await act(async () => result.current.connect(MockMCPServerConfig));
		expect(result.current.connectingServerId).toBeNull();
		expect(connect).not.toHaveBeenCalled();
	});

	it("closes the popup and reports the error when the sign-in cannot start", async () => {
		const { popup } = createPopup();
		const close = vi.spyOn(popup, "close");
		vi.spyOn(window, "open").mockReturnValue(popup);
		const error = new Error("connect failed");
		vi.spyOn(API.experimental, "connectMCPServerOAuth2").mockRejectedValue(
			error,
		);
		const { result, onStartError } = renderFlow();

		act(() => result.current.connect(MockMCPServerConfig));
		await waitFor(() =>
			expect(onStartError).toHaveBeenCalledWith(MockMCPServerConfig, error),
		);
		expect(close).toHaveBeenCalledTimes(1);
		expect(result.current.connectingServerId).toBeNull();
	});

	it("does not send the popup to a URL that is not http or https", async () => {
		const { popup } = createPopup();
		// jsdom runs a javascript: URL that a window is sent to, unless the
		// window closes first. With close as a no-op, alert tells whether
		// the hook sent the popup to the URL.
		const close = vi.spyOn(popup, "close").mockImplementation(() => {});
		const alert = vi.spyOn(popup, "alert").mockImplementation(() => {});
		vi.spyOn(window, "open").mockReturnValue(popup);
		vi.spyOn(API.experimental, "connectMCPServerOAuth2").mockResolvedValue({
			// oxlint-disable-next-line eslint/no-script-url -- Deliberately unsafe input exercises URL rejection.
			url: "javascript:alert(document.domain)",
		});
		const { result, onStartError } = renderFlow();

		act(() => result.current.connect(MockMCPServerConfig));
		await waitFor(() =>
			expect(onStartError).toHaveBeenCalledWith(
				MockMCPServerConfig,
				expect.any(Error),
			),
		);
		expect(close).toHaveBeenCalledTimes(1);
		expect(result.current.connectingServerId).toBeNull();
		expect(alert).not.toHaveBeenCalled();
	});

	it("refreshes but does not report success for an unsolicited completion", () => {
		const { onAuthComplete, onFlowSuccess } = renderFlow();

		dispatchComplete("mcp-github", window);
		expect(onAuthComplete).toHaveBeenCalledWith("mcp-github");
		expect(onFlowSuccess).not.toHaveBeenCalled();
	});

	it("does not report success for a completion about another server", () => {
		const { popup } = createPopup();
		vi.spyOn(window, "open").mockReturnValue(popup);
		mockConnect();
		const { result, onAuthComplete, onFlowSuccess } = renderFlow();

		act(() => result.current.connect(MockMCPServerConfig));
		dispatchComplete("mcp-linear", popup);
		expect(onAuthComplete).toHaveBeenCalledWith("mcp-linear");
		expect(onFlowSuccess).not.toHaveBeenCalled();
	});

	it("reports success when the popup closes before its completion message arrives", async () => {
		const { popup, closePopup } = createPopup();
		vi.spyOn(window, "open").mockReturnValue(popup);
		mockConnect();
		const { result, onFlowSuccess } = renderFlow();

		act(() => result.current.connect(MockMCPServerConfig));
		closePopup();
		await waitFor(() => expect(result.current.connectingServerId).toBeNull(), {
			timeout: 2_000,
		});
		dispatchComplete(MockMCPServerConfig.id, popup);
		expect(onFlowSuccess).toHaveBeenCalledWith(MockMCPServerConfig);
	});
});
