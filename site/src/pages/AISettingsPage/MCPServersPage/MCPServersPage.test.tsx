import { composeStories } from "@storybook/react-vite";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import type { Permissions } from "#/modules/permissions";
import {
	MockDefaultOrganization,
	MockNoPermissions,
	MockOrganization2,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import AddMCPServerPage from "./AddMCPServerPage/AddMCPServerPage";
import MCPServersPage from "./MCPServersPage";
import * as stories from "./MCPServersPage.stories";
import { orgSearchParam } from "./organizationParam";
import { MockCoderMCPServer, MockGitHubMCPServer } from "./testFixtures";
import UpdateMCPServerPage from "./UpdateMCPServerPage/UpdateMCPServerPage";

const {
	ListUsesDefaultOrganization,
	OrgAdminCanViewMCPServers,
	ListSwitchesOrganization,
	OrgAdminCanAddMCPServer,
	AddDeniedDeepLinkedOrganization,
} = composeStories(stories);

const mockAuthState = vi.hoisted(
	(): {
		permissions: Partial<Permissions>;
		organizations: readonly TypesGen.Organization[];
	} => ({ permissions: {}, organizations: [] }),
);

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserOwner,
		permissions: { ...MockNoPermissions, ...mockAuthState.permissions },
	}),
}));

vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({ organizations: mockAuthState.organizations }),
}));

const MockOrganization2MCPServer: TypesGen.MCPServerConfig = {
	...MockGitHubMCPServer,
	organization_id: MockOrganization2.id,
};

const mcpPermissions =
	(grants: Record<string, readonly TypesGen.RBACAction[]>) =>
	({ checks }: TypesGen.AuthorizationRequest) =>
		Promise.resolve(
			Object.fromEntries(
				Object.entries(checks).map(([key, { object, action }]) => [
					key,
					object.resource_type === "mcp_server_config" &&
						Boolean(grants[object.organization_id ?? ""]?.includes(action)),
				]),
			),
		);

const renderMCPServersRoutes = (
	initialEntry: string,
	{
		list = <MCPServersPage />,
		add = <AddMCPServerPage />,
		permissions = { editDeploymentConfig: true },
		organizations = [MockDefaultOrganization, MockOrganization2],
	}: {
		list?: React.ReactElement;
		add?: React.ReactElement;
		permissions?: Partial<Permissions>;
		organizations?: readonly TypesGen.Organization[];
	} = {},
) => {
	mockAuthState.permissions = permissions;
	mockAuthState.organizations = organizations;
	const router = createMemoryRouter(
		[
			{ path: "/ai/settings/mcp-servers", element: list },
			{ path: "/ai/settings/mcp-servers/add", element: add },
			{
				path: "/ai/settings/mcp-servers/:serverId",
				element: <UpdateMCPServerPage />,
			},
		],
		{ initialEntries: [initialEntry] },
	);
	return { ...renderWithRouter(router), router };
};

describe("MCPServersPage", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("fetches servers for the default organization", async () => {
		const getServers = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockResolvedValue([MockCoderMCPServer]);
		renderMCPServersRoutes("/ai/settings/mcp-servers", {
			list: <ListUsesDefaultOrganization />,
			organizations: [MockDefaultOrganization],
		});
		await waitFor(() => {
			expect(getServers).toHaveBeenCalledWith(MockDefaultOrganization.id);
		});
	});

	it("keeps read-only org admins on the list when they click a server", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			mcpPermissions({
				[MockDefaultOrganization.id]: ["read"],
			}),
		);
		vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([
			MockCoderMCPServer,
		]);
		const user = userEvent.setup();
		const { router } = renderMCPServersRoutes("/ai/settings/mcp-servers", {
			list: <OrgAdminCanViewMCPServers />,
			permissions: { viewAnyMCPServerConfigs: true },
			organizations: [MockDefaultOrganization],
		});

		await user.click(await screen.findByRole("cell", { name: /Coder/ }));
		expect(router.state.location.pathname).toBe("/ai/settings/mcp-servers");
	});

	it("lets an update-only admin edit and toggle a server in the authorized organization", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			mcpPermissions({
				[MockOrganization2.id]: ["update"],
			}),
		);
		const getServers = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockResolvedValue([MockOrganization2MCPServer]);
		const mockEditableServer = {
			...MockOrganization2MCPServer,
			auth_type: "none",
		};
		const getServer = vi
			.spyOn(API.experimental, "getMCPServerConfig")
			.mockResolvedValue(mockEditableServer);
		const updateServer = vi
			.spyOn(API.experimental, "updateMCPServerConfig")
			.mockResolvedValue({ ...mockEditableServer, enabled: false });
		const user = userEvent.setup();
		renderMCPServersRoutes(
			`/ai/settings/mcp-servers?${orgSearchParam}=${MockDefaultOrganization.name}`,
			{ permissions: { updateAnyMCPServerConfig: true } },
		);

		await user.click(await screen.findByRole("cell", { name: /GitHub/ }));
		expect(getServers).toHaveBeenCalledExactlyOnceWith(MockOrganization2.id);
		await waitFor(() => {
			expect(getServer).toHaveBeenCalledWith(
				MockOrganization2.id,
				MockOrganization2MCPServer.id,
			);
		});

		const toggle = await screen.findByRole("switch", {
			name: "Server enabled",
		});
		await user.click(toggle);
		await waitFor(() =>
			expect(updateServer).toHaveBeenCalledWith(
				MockOrganization2.id,
				MockOrganization2MCPServer.id,
				{ enabled: !MockOrganization2MCPServer.enabled },
			),
		);
		await waitFor(() => expect(toggle).toBeEnabled());
		await user.click(screen.getByRole("button", { name: /authentication/i }));
		await user.click(
			screen.getByRole("combobox", { name: /authentication method/i }),
		);
		await screen.findByRole("listbox");
		expect(
			screen.queryByRole("option", { name: "User OIDC identity" }),
		).toBeNull();
		await user.keyboard("{Escape}");
		await user.type(screen.getByLabelText(/display name/i), " v2");
		await user.click(screen.getByRole("button", { name: "Update server" }));
		await waitFor(() =>
			expect(updateServer).toHaveBeenCalledWith(
				MockOrganization2.id,
				MockOrganization2MCPServer.id,
				expect.objectContaining({ display_name: "GitHub v2" }),
			),
		);
	});

	it("navigates to the create-only organization when clicking Add server from a view-only organization", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			mcpPermissions({
				[MockDefaultOrganization.id]: ["read"],
				[MockOrganization2.id]: ["create"],
			}),
		);
		const getServers = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockResolvedValue([MockCoderMCPServer]);
		const user = userEvent.setup();
		const { router } = renderMCPServersRoutes("/ai/settings/mcp-servers", {
			permissions: {
				viewAnyMCPServerConfigs: true,
				createAnyMCPServerConfig: true,
			},
		});

		await user.click(
			await screen.findByRole("button", {
				name: `Add server to ${MockOrganization2.display_name}`,
			}),
		);
		expect(getServers).toHaveBeenCalledWith(MockDefaultOrganization.id);
		expect(router.state.location.pathname).toBe("/ai/settings/mcp-servers/add");
		expect(
			new URLSearchParams(router.state.location.search).get(orgSearchParam),
		).toBe(MockOrganization2.name);
	});

	it("skips filtered servers in keyboard navigation and restores them when search clears", async () => {
		vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([
			MockCoderMCPServer,
			MockGitHubMCPServer,
		]);
		const user = userEvent.setup();
		renderMCPServersRoutes("/ai/settings/mcp-servers", {
			list: <ListUsesDefaultOrganization />,
			organizations: [MockDefaultOrganization],
		});

		const search = screen.getByRole("searchbox", { name: "Search servers" });
		await user.type(search, "github");
		await user.tab();
		expect(screen.getByRole("button", { name: /GitHub/ })).toHaveFocus();

		await user.type(search, "-no-match");
		await user.tab();
		expect(document.activeElement).not.toBe(
			screen.queryByRole("button", { name: /Coder/ }),
		);
		expect(document.activeElement).not.toBe(
			screen.queryByRole("button", { name: /GitHub/ }),
		);

		await user.clear(search);
		await user.tab();
		expect(screen.getByRole("button", { name: /Coder/ })).toHaveFocus();
		await user.tab();
		expect(screen.getByRole("button", { name: /GitHub/ })).toHaveFocus();
	});

	it("switches organizations and refetches servers for the newly selected organization", async () => {
		const getServers = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockImplementation(async (organization) =>
				organization === MockOrganization2.id
					? [MockOrganization2MCPServer]
					: [MockCoderMCPServer],
			);
		const user = userEvent.setup();
		const { router } = renderMCPServersRoutes("/ai/settings/mcp-servers", {
			list: <ListSwitchesOrganization />,
		});

		await user.type(
			screen.getByRole("searchbox", { name: "Search servers" }),
			"coder",
		);
		expect(getServers).toHaveBeenCalledExactlyOnceWith(
			MockDefaultOrganization.id,
		);
		await user.click(
			screen.getByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		);
		// The avatar fallback contributes its initials to the accessible name.
		await user.click(
			await screen.findByRole("option", {
				name: `MY${MockOrganization2.display_name}`,
			}),
		);

		await waitFor(() => {
			expect(getServers).toHaveBeenLastCalledWith(MockOrganization2.id);
		});
		expect(
			new URLSearchParams(router.state.location.search).get(orgSearchParam),
		).toBe(MockOrganization2.name);
		expect(
			screen.getByRole("searchbox", { name: "Search servers" }),
		).toHaveValue("");
	});

	it("lets a create-only org admin create a server and resets the form in place", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			mcpPermissions({
				[MockDefaultOrganization.id]: ["create"],
				[MockOrganization2.id]: ["create"],
			}),
		);
		const createServer = vi
			.spyOn(API.experimental, "createMCPServerConfig")
			.mockResolvedValue(MockOrganization2MCPServer);
		const user = userEvent.setup();
		const { router } = renderMCPServersRoutes("/ai/settings/mcp-servers/add", {
			permissions: { createAnyMCPServerConfig: true },
		});

		await user.click(
			await screen.findByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		);
		await user.click(
			await screen.findByRole("option", {
				name: `MY${MockOrganization2.display_name}`,
			}),
		);
		await user.type(await screen.findByLabelText(/display name/i), "GitHub");
		await user.type(
			screen.getByLabelText(/server url/i),
			MockGitHubMCPServer.url,
		);
		await user.click(screen.getByRole("button", { name: "Add server" }));

		await waitFor(() => {
			expect(screen.getByLabelText(/display name/i)).toHaveValue("");
		});
		expect(createServer).toHaveBeenCalledExactlyOnceWith(
			MockOrganization2.id,
			expect.objectContaining({
				display_name: "GitHub",
				slug: "github",
				url: MockGitHubMCPServer.url,
			}),
		);
		expect(screen.getByLabelText(/^slug/i)).toHaveValue("");
		expect(screen.getByLabelText(/server url/i)).toHaveValue("");
		expect(screen.getByRole("button", { name: "Add server" })).toBeDisabled();
		expect(router.state.location.pathname).toBe("/ai/settings/mcp-servers/add");
		expect(
			new URLSearchParams(router.state.location.search).get(orgSearchParam),
		).toBe(MockOrganization2.name);
	});

	it.each([
		{
			selection: "explicit",
			search: `?${orgSearchParam}=${MockOrganization2.name}`,
			selected: MockOrganization2,
			other: MockDefaultOrganization,
		},
		{
			selection: "implicit",
			search: "",
			selected: MockDefaultOrganization,
			other: MockOrganization2,
		},
	])(
		"keeps the $selection add organization pinned and moves focus to access denial after revocation",
		async ({ search, selected, other }) => {
			vi.spyOn(API, "checkAuthorization")
				.mockImplementationOnce(
					mcpPermissions({
						[selected.id]: ["create"],
						[other.id]: ["create"],
					}),
				)
				.mockImplementation(mcpPermissions({ [other.id]: ["create"] }));
			const user = userEvent.setup();
			const { queryClient, router } = renderMCPServersRoutes(
				`/ai/settings/mcp-servers/add${search}`,
				{
					permissions: { createAnyMCPServerConfig: true },
				},
			);

			await user.type(
				await screen.findByLabelText(/display name/i),
				"Draft server",
			);
			expect(
				new URLSearchParams(router.state.location.search).get(orgSearchParam),
			).toBe(selected.name);
			await act(() => queryClient.refetchQueries({ type: "active" }));

			await waitFor(() => {
				expect(
					screen.getByRole("dialog", { name: /don't have permission/i }),
				).toHaveFocus();
			});
			expect(
				new URLSearchParams(router.state.location.search).get(orgSearchParam),
			).toBe(selected.name);
		},
	);

	it("preserves entered form values when creating an MCP server fails", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			mcpPermissions({
				[MockDefaultOrganization.id]: ["read", "create"],
			}),
		);
		const createServer = vi
			.spyOn(API.experimental, "createMCPServerConfig")
			.mockRejectedValue(
				mockApiError({ message: "Invalid client credentials." }),
			);
		const user = userEvent.setup();
		renderMCPServersRoutes("/ai/settings/mcp-servers/add", {
			add: <OrgAdminCanAddMCPServer />,
			organizations: [MockDefaultOrganization],
			permissions: {
				viewAnyMCPServerConfigs: true,
				createAnyMCPServerConfig: true,
			},
		});

		await user.type(await screen.findByLabelText(/display name/i), "GitHub");
		await user.type(
			screen.getByLabelText(/server url/i),
			MockGitHubMCPServer.url,
		);
		await user.click(screen.getByRole("button", { name: /authentication/i }));
		await user.click(
			screen.getByRole("combobox", { name: /authentication method/i }),
		);
		await user.click(screen.getByRole("option", { name: "OAuth2" }));
		await user.click(
			await screen.findByRole("combobox", { name: /client registration/i }),
		);
		await user.click(screen.getByRole("option", { name: "Manual" }));
		await user.type(await screen.findByLabelText(/client id/i), "client-id");
		await user.type(screen.getByLabelText(/client secret/i), "secret");
		await user.type(
			screen.getByLabelText(/authorization url/i),
			"https://idp.example.com/authorize",
		);
		await user.type(
			screen.getByLabelText(/token url/i),
			"https://idp.example.com/token",
		);
		await user.click(screen.getByRole("button", { name: "Add server" }));

		await screen.findByText("Invalid client credentials.");
		expect(createServer).toHaveBeenCalledWith(
			MockDefaultOrganization.id,
			expect.objectContaining({
				auth_type: "oauth2",
				oauth2_client_id: "client-id",
			}),
		);
		expect(screen.getByLabelText(/display name/i)).toHaveValue("GitHub");
		expect(screen.getByLabelText(/^slug/i)).toHaveValue("github");
		expect(screen.getByLabelText(/server url/i)).toHaveValue(
			MockGitHubMCPServer.url,
		);
		expect(screen.getByLabelText(/client id/i)).toHaveValue("client-id");
		expect(screen.getByLabelText(/client secret/i)).toHaveValue("secret");
	});

	it("allows switching from a deep-linked non-creatable organization to a creatable one", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			mcpPermissions({
				[MockDefaultOrganization.id]: ["read", "create"],
				[MockOrganization2.id]: ["read"],
			}),
		);
		const user = userEvent.setup();
		const { router } = renderMCPServersRoutes(
			`/ai/settings/mcp-servers/add?${orgSearchParam}=${MockOrganization2.name}`,
			{
				add: <AddDeniedDeepLinkedOrganization />,
				permissions: {
					viewAnyMCPServerConfigs: true,
					createAnyMCPServerConfig: true,
				},
			},
		);

		await user.click(
			await screen.findByRole("combobox", {
				name: `Organization ${MockOrganization2.display_name}`,
			}),
		);
		await user.click(
			await screen.findByRole("option", {
				name: `MY${MockDefaultOrganization.display_name}`,
			}),
		);
		await user.type(
			await screen.findByLabelText(/display name/i),
			"Draft server",
		);
		expect(
			new URLSearchParams(router.state.location.search).get(orgSearchParam),
		).toBe(MockDefaultOrganization.name);
		expect(screen.getByLabelText(/^slug/i)).toHaveValue("draft-server");
	});

	it("fetches server details only after navigating from a denied update link to an authorized organization", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			mcpPermissions({
				[MockOrganization2.id]: ["update"],
			}),
		);
		const getServer = vi
			.spyOn(API.experimental, "getMCPServerConfig")
			.mockResolvedValue(MockOrganization2MCPServer);
		const path = `/ai/settings/mcp-servers/${MockOrganization2MCPServer.id}?${orgSearchParam}=`;
		const { router } = renderMCPServersRoutes(
			`${path}${MockDefaultOrganization.name}`,
			{
				permissions: { updateAnyMCPServerConfig: true },
			},
		);

		await waitFor(() => {
			expect(
				screen.getByRole("dialog", { name: /don't have permission/i }),
			).toHaveFocus();
		});
		expect(getServer).not.toHaveBeenCalled();
		await act(() => router.navigate(`${path}${MockOrganization2.name}`));
		await waitFor(() => {
			expect(getServer).toHaveBeenCalledExactlyOnceWith(
				MockOrganization2.id,
				MockOrganization2MCPServer.id,
			);
		});
	});
});
