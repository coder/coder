import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { SESSION_TOKEN_PLACEHOLDER } from "#/modules/apps/apps";
import {
	MockBuildInfo,
	MockHealthyWildWorkspaceProxy,
	MockListeningPortsResponse,
	MockSharedPortsResponse,
	MockStoppedWorkspace,
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceApp,
} from "#/testHelpers/entities";
import { captureLocationHref } from "#/testHelpers/location";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { belowMdViewportMediaQuery } from "#/utils/mobile";
import { WorkspacePill } from "./WorkspacePill";
import * as stories from "./WorkspacePill.stories";

const { MobilePortsInlinePanelOpen, WithStoppedWorkspace } =
	composeStories(stories);

const originalMatchMedia = window.matchMedia;

const mockTokenApp = {
	...MockWorkspaceApp,
	external: true,
	display_name: "Token App",
	url: `vscode://coder.coder-remote/open?url=${new URL(MockBuildInfo.dashboard_url).origin}&token=${SESSION_TOKEN_PLACEHOLDER}`,
};

const renderWorkspacePill = () => {
	const getApiKey = vi
		.spyOn(API, "getApiKey")
		.mockResolvedValue({ key: "minted-key" });
	const navigate = captureLocationHref();
	renderWithAuth(
		<WorkspacePill
			workspace={MockWorkspace}
			agent={{ ...MockWorkspaceAgent, display_apps: [], apps: [mockTokenApp] }}
			chatId="chat-id"
		/>,
	);
	return { user: userEvent.setup(), getApiKey, navigate };
};

describe("WorkspacePill", () => {
	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it("does not mint another session key when a token app is activated again", async () => {
		const { user, getApiKey, navigate } = renderWorkspacePill();

		await user.click(
			await screen.findByRole("button", {
				name: `${MockWorkspace.name} workspace menu`,
			}),
		);
		(await screen.findByRole("menuitem", { name: "Token App" })).focus();
		await user.keyboard("{Enter}");
		await waitFor(() => expect(navigate).toHaveBeenCalledTimes(1));
		await user.keyboard("{Enter}");

		expect(getApiKey).toHaveBeenCalledTimes(1);
	});

	it("blocks launching apps or opening Ports while the workspace is stopped", async () => {
		const getApiKey = vi
			.spyOn(API, "getApiKey")
			.mockResolvedValue({ key: "minted-key" });
		const openWindow = vi.spyOn(window, "open").mockReturnValue(null);
		const navigate = captureLocationHref();
		const onRemoveWorkspace = vi.fn();
		const user = userEvent.setup();
		renderWithAuth(
			<WithStoppedWorkspace onRemoveWorkspace={onRemoveWorkspace} />,
		);

		await user.click(
			await screen.findByRole("button", {
				name: `${MockStoppedWorkspace.name} workspace menu`,
			}),
		);
		for (const name of [
			"VS Code",
			"VS Code Insiders",
			"Terminal",
			"JetBrains Gateway",
			"Cursor",
			/^Ports\b/,
		]) {
			const item = screen.getByRole("menuitem", { name });
			expect(item).toHaveAttribute("aria-disabled", "true");
			await user.click(item);
		}
		for (const name of ["JetBrains Gateway", "Cursor"]) {
			expect(screen.getByRole("menuitem", { name })).not.toHaveAttribute(
				"href",
			);
		}
		expect(screen.getByRole("menuitem", { name: /^Ports\b/ })).toHaveAttribute(
			"aria-expanded",
			"false",
		);
		expect(getApiKey).not.toHaveBeenCalled();
		expect(openWindow).not.toHaveBeenCalled();
		expect(navigate).not.toHaveBeenCalled();

		await user.click(
			screen.getByRole("menuitem", { name: "Detach workspace" }),
		);
		expect(onRemoveWorkspace).toHaveBeenCalledOnce();
	});

	it("navigates the mobile inline ports panel, manages focus, and resets to the root view after Escape", async () => {
		vi.stubGlobal("matchMedia", (query: string) => {
			const result = originalMatchMedia(query);
			return query === belowMdViewportMediaQuery
				? { ...result, matches: true }
				: result;
		});
		vi.spyOn(API, "getWorkspaceProxies").mockResolvedValue({
			regions: [MockHealthyWildWorkspaceProxy],
		});
		vi.spyOn(API, "getAgentListeningPorts").mockResolvedValue(
			MockListeningPortsResponse,
		);
		vi.spyOn(API, "getWorkspaceAgentSharedPorts").mockResolvedValue(
			MockSharedPortsResponse,
		);

		renderWithAuth(<MobilePortsInlinePanelOpen />);
		const user = userEvent.setup();

		const menuButton = await screen.findByRole("button", {
			name: `${MockWorkspace.name} workspace menu`,
		});
		await user.click(menuButton);

		await user.click(
			await screen.findByRole("menuitem", { name: /Ports \(\d+\)/ }),
		);
		await waitFor(() => {
			expect(screen.getByRole("menuitem", { name: /Back/ })).toHaveFocus();
		});

		await user.keyboard("{Enter}");
		await waitFor(() => {
			expect(screen.getByRole("menuitem", { name: /Ports/ })).toHaveFocus();
		});

		await user.keyboard("{Enter}");
		await waitFor(() => {
			expect(screen.getByRole("menuitem", { name: /Back/ })).toHaveFocus();
		});

		await user.keyboard("{Escape}");
		await waitFor(() => expect(menuButton).toHaveFocus());

		await user.keyboard("{Enter}");
		const portsItem = await screen.findByRole("menuitem", {
			name: /Ports \(\d+\)/,
		});
		await user.keyboard("ports");
		await waitFor(() => expect(portsItem).toHaveFocus());
		await user.keyboard("{Enter}");
		await waitFor(() => {
			expect(screen.getByRole("menuitem", { name: /Back/ })).toHaveFocus();
		});
	});
});
