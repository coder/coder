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
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceApp,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { belowMdViewportMediaQuery } from "#/utils/mobile";
import { WorkspacePill } from "./WorkspacePill";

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
	const navigate = vi.fn<(url: string) => void>();
	const { origin, href } = location;
	// jsdom can't navigate to custom protocols, so capture the assignment.
	vi.stubGlobal("location", {
		origin,
		get href() {
			return href;
		},
		set href(url: string) {
			navigate(url);
		},
	});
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
		vi.unstubAllGlobals();
		vi.restoreAllMocks();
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

	it("invokes onRemoveWorkspace when Detach workspace is clicked", async () => {
		const onRemoveWorkspace = vi.fn();
		renderWithAuth(
			<WorkspacePill
				workspace={MockWorkspace}
				agent={MockWorkspaceAgent}
				chatId="chat-id"
				onRemoveWorkspace={onRemoveWorkspace}
			/>,
		);
		const user = userEvent.setup();

		await user.click(
			await screen.findByRole("button", {
				name: `${MockWorkspace.name} workspace menu`,
			}),
		);
		await user.click(
			await screen.findByRole("menuitem", { name: "Detach workspace" }),
		);

		expect(onRemoveWorkspace).toHaveBeenCalledTimes(1);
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

		renderWithAuth(
			<WorkspacePill
				workspace={MockWorkspace}
				agent={{ ...MockWorkspaceAgent, name: "a-workspace-agent" }}
				chatId="chat-id"
			/>,
		);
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
			expect(
				screen.queryByRole("menuitem", { name: "View workspace" }),
			).toBeNull();
		});

		await user.click(screen.getByRole("menuitem", { name: /Back/ }));
		await waitFor(() => {
			expect(screen.getByRole("menuitem", { name: /Ports/ })).toHaveFocus();
			expect(screen.queryByText("Listening ports")).toBeNull();
		});

		await user.click(screen.getByRole("menuitem", { name: /Ports \(\d+\)/ }));
		await waitFor(() => {
			expect(screen.getByRole("menuitem", { name: /Back/ })).toHaveFocus();
		});

		await user.keyboard("{Escape}");
		await waitFor(() => {
			expect(screen.queryByText("Listening ports")).toBeNull();
		});

		await user.click(menuButton);
		await screen.findByRole("menuitem", { name: "View workspace" });
		expect(screen.queryByText("Listening ports")).toBeNull();
	});
});
