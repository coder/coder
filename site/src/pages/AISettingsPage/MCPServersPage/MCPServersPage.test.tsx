import { composeStories } from "@storybook/react-vite";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { organizationsPermissions } from "#/api/queries/organizations";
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
	AddDeepLinkedNonCreatableOrganizationCanSwitch,
} = composeStories(stories);

const mockAuthState = vi.hoisted(
	(): {
		permissions: Partial<Permissions>;
		organizations: readonly TypesGen.Organization[];
	} => ({
		permissions: { editDeploymentConfig: true },
		organizations: [],
	}),
);

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserOwner,
		permissions: { ...MockNoPermissions, ...mockAuthState.permissions },
	}),
}));

vi.mock("#/modules/dashboard/useDashboard", () => ({
	useDashboard: () => ({
		organizations: mockAuthState.organizations,
	}),
}));

const MockOrganization2MCPServer: TypesGen.MCPServerConfig = {
	...MockCoderMCPServer,
	id: "mcp-org2",
	display_name: "Org2 Search",
	slug: "org2-search",
	organization_id: MockOrganization2.id,
};

type MCPOrganizationPermissions = Readonly<{
	view?: boolean;
	create?: boolean;
	update?: boolean;
	delete?: boolean;
	share?: boolean;
}>;

const organizationPermissionsResponse = (
	permissionsByOrganizationId: Readonly<
		Record<string, MCPOrganizationPermissions>
	>,
	checks: Readonly<Record<string, TypesGen.AuthorizationCheck>>,
) =>
	Object.fromEntries(
		Object.keys(checks).map((key) => {
			const separator = key.indexOf(".");
			const organizationId = key.slice(0, separator);
			const permission = key.slice(separator + 1);
			const permissions = permissionsByOrganizationId[organizationId];
			const allowed =
				permission === "viewMCPServerConfigs"
					? permissions?.view
					: permission === "createMCPServerConfig"
						? permissions?.create
						: permission === "updateMCPServerConfig"
							? permissions?.update
							: permission === "deleteMCPServerConfig"
								? permissions?.delete
								: permission === "shareMCPServerConfig"
									? permissions?.share
									: false;
			return [key, Boolean(allowed)];
		}),
	);

const mockOrganizationPermissions = (
	permissionsByOrganizationId: Readonly<
		Record<string, MCPOrganizationPermissions>
	>,
) =>
	vi
		.spyOn(API, "checkAuthorization")
		.mockImplementation(async ({ checks }) =>
			organizationPermissionsResponse(permissionsByOrganizationId, checks),
		);

const renderMCPServersRoutes = (
	initialEntry: string,
	{
		list = <MCPServersPage />,
		add = <AddMCPServerPage />,
	}: { list?: React.ReactElement; add?: React.ReactElement } = {},
) => {
	const router = createMemoryRouter(
		[
			{
				path: "/ai/settings/mcp-servers",
				element: list,
			},
			{
				path: "/ai/settings/mcp-servers/add",
				element: add,
			},
			{
				path: "/ai/settings/mcp-servers/:serverId",
				element: <UpdateMCPServerPage />,
			},
		],
		{ initialEntries: [initialEntry] },
	);
	const result = renderWithRouter(router);
	return { ...result, router };
};

describe("MCPServersPage", () => {
	afterEach(() => {
		mockAuthState.permissions = { editDeploymentConfig: true };
		mockAuthState.organizations = [MockDefaultOrganization];
		vi.restoreAllMocks();
	});

	it("fetches servers for the default organization and hides the org picker when only one org exists", async () => {
		mockAuthState.permissions = { editDeploymentConfig: true };
		mockAuthState.organizations = [MockDefaultOrganization];
		const getServers = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockResolvedValue([MockCoderMCPServer]);

		renderMCPServersRoutes("/ai/settings/mcp-servers", {
			list: <ListUsesDefaultOrganization />,
		});

		await waitFor(() => {
			expect(getServers).toHaveBeenCalledWith(MockDefaultOrganization.id);
		});
		await screen.findByText("Coder");
		expect(
			screen.queryByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		).toBeNull();
	});

	it("prevents read-only org admins from adding or opening MCP servers", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: true,
			createAnyMCPServerConfig: false,
			updateAnyMCPServerConfig: false,
		};
		mockAuthState.organizations = [MockDefaultOrganization];
		mockOrganizationPermissions({
			[MockDefaultOrganization.id]: { view: true },
		});
		vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([
			MockCoderMCPServer,
		]);

		renderMCPServersRoutes("/ai/settings/mcp-servers", {
			list: <OrgAdminCanViewMCPServers />,
		});

		await screen.findByRole("cell", { name: /Coder/ });
		expect(screen.queryByRole("button", { name: "Add server" })).toBeNull();
		expect(screen.queryByRole("button", { name: /Coder/ })).toBeNull();
	});

	it("falls back to an authorized organization when an update-only org admin requests an unauthorized org", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: false,
			createAnyMCPServerConfig: false,
			updateAnyMCPServerConfig: true,
			deleteAnyMCPServerConfig: false,
		};
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		mockOrganizationPermissions({
			[MockOrganization2.id]: { update: true },
		});
		const getServers = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockImplementation(async (organization) =>
				organization === MockOrganization2.id
					? [MockOrganization2MCPServer]
					: [MockCoderMCPServer],
			);

		renderMCPServersRoutes(
			`/ai/settings/mcp-servers?${orgSearchParam}=${MockDefaultOrganization.name}`,
		);

		await screen.findByRole("cell", { name: /Org2 Search/ });
		expect(getServers).toHaveBeenCalledWith(MockOrganization2.id);
		expect(screen.queryByText("Coder")).toBeNull();
		expect(
			screen.queryByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		).toBeNull();
	});

	it("navigates to the create-only organization when clicking Add server from a view-only organization", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: true,
			createAnyMCPServerConfig: true,
			updateAnyMCPServerConfig: false,
			deleteAnyMCPServerConfig: false,
		};
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		mockOrganizationPermissions({
			[MockDefaultOrganization.id]: { view: true },
			[MockOrganization2.id]: { create: true },
		});
		vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([
			MockCoderMCPServer,
		]);
		const user = userEvent.setup();
		const { router } = renderMCPServersRoutes("/ai/settings/mcp-servers");

		await screen.findByText("Coder");
		expect(
			screen.queryByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		).toBeNull();

		const addButton = screen.getByRole("button", {
			name: `Add server to ${MockOrganization2.display_name}`,
		});
		expect(addButton).toHaveAttribute(
			"title",
			`Add server to ${MockOrganization2.display_name}`,
		);
		await user.click(addButton);

		await waitFor(() => {
			expect(router.state.location.pathname).toBe(
				"/ai/settings/mcp-servers/add",
			);
			expect(
				new URLSearchParams(router.state.location.search).get(orgSearchParam),
			).toBe(MockOrganization2.name);
		});
	});

	it("filters servers by search query and restores the list when cleared", async () => {
		mockAuthState.permissions = { editDeploymentConfig: true };
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([
			MockCoderMCPServer,
			MockGitHubMCPServer,
		]);
		const user = userEvent.setup();
		renderMCPServersRoutes("/ai/settings/mcp-servers", {
			list: <ListSwitchesOrganization />,
		});

		await screen.findByText("Coder");
		expect(screen.getByRole("button", { name: /GitHub/ })).toBeDefined();

		const search = screen.getByRole("searchbox", { name: "Search servers" });
		await user.type(search, "github");
		expect(screen.queryByText("Coder")).toBeNull();
		expect(screen.getByRole("button", { name: /GitHub/ })).toBeDefined();

		await user.clear(search);
		await user.type(search, "no-such-server");
		expect(screen.queryByText("GitHub")).toBeNull();
		expect(screen.getByText("No servers match your search").textContent).toBe(
			"No servers match your search",
		);

		await user.clear(search);
		expect(screen.getByRole("button", { name: /Coder/ })).toBeDefined();
		expect(screen.getByRole("button", { name: /GitHub/ })).toBeDefined();
	});

	it("switches organizations and refetches servers for the newly selected organization", async () => {
		mockAuthState.permissions = { editDeploymentConfig: true };
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		const getServers = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockImplementation(async (organization) =>
				organization === MockOrganization2.id
					? [MockOrganization2MCPServer]
					: [MockCoderMCPServer],
			);
		const user = userEvent.setup();
		renderMCPServersRoutes("/ai/settings/mcp-servers", {
			list: <ListSwitchesOrganization />,
		});

		await screen.findByText("Coder");
		await user.click(
			screen.getByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockOrganization2.display_name),
			}),
		);

		await screen.findByText("Org2 Search");
		expect(screen.queryByText("Coder")).toBeNull();
		expect(getServers).toHaveBeenCalledWith(MockOrganization2.id);
	});

	it("lets a create-only org admin create a server and resets the form in place", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: false,
			createAnyMCPServerConfig: true,
			updateAnyMCPServerConfig: false,
		};
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		mockOrganizationPermissions({
			[MockDefaultOrganization.id]: { view: true, create: true },
			[MockOrganization2.id]: { create: true },
		});
		const createServer = vi
			.spyOn(API.experimental, "createMCPServerConfig")
			.mockResolvedValue(MockOrganization2MCPServer);
		const user = userEvent.setup();
		const { router } = renderMCPServersRoutes("/ai/settings/mcp-servers/add");

		await user.click(
			await screen.findByRole("combobox", {
				name: `Organization ${MockDefaultOrganization.display_name}`,
			}),
		);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockOrganization2.display_name),
			}),
		);

		const displayName = await screen.findByLabelText(/display name/i);
		expect(
			screen.queryByRole("link", { name: /back to mcp servers/i }),
		).toBeNull();
		expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();

		await user.type(displayName, "GitHub");
		await user.type(
			screen.getByLabelText(/server url/i),
			"https://api.githubcopilot.com/mcp/",
		);
		await user.click(screen.getByRole("button", { name: "Add server" }));

		await waitFor(() => {
			expect(createServer).toHaveBeenCalledWith(
				MockOrganization2.id,
				expect.objectContaining({ display_name: "GitHub" }),
			);
		});
		await screen.findByText(
			`MCP server "${MockOrganization2MCPServer.display_name}" added.`,
		);
		expect(screen.getByLabelText(/display name/i)).toHaveValue("");
		expect(screen.getByLabelText(/^slug/i)).toHaveValue("");
		expect(screen.getByLabelText(/server url/i)).toHaveValue("");
		expect(screen.getByRole("button", { name: "Add server" })).toBeDisabled();
		expect(router.state.location.pathname).toBe("/ai/settings/mcp-servers/add");
	});

	it("does not fall back to another org when permissions are revoked for an explicit add org", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: false,
			createAnyMCPServerConfig: true,
			updateAnyMCPServerConfig: false,
			deleteAnyMCPServerConfig: false,
		};
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		const checkAuthorization = mockOrganizationPermissions({
			[MockDefaultOrganization.id]: {},
			[MockOrganization2.id]: { create: true },
		});
		checkAuthorization.mockImplementationOnce(async ({ checks }) =>
			organizationPermissionsResponse(
				{
					[MockDefaultOrganization.id]: { view: true, create: true },
					[MockOrganization2.id]: { create: true },
				},
				checks,
			),
		);
		const user = userEvent.setup();
		const { queryClient } = renderMCPServersRoutes(
			`/ai/settings/mcp-servers/add?${orgSearchParam}=${MockDefaultOrganization.name}`,
		);

		await user.type(
			await screen.findByLabelText(/display name/i),
			"Draft server",
		);
		await act(() =>
			queryClient.refetchQueries({
				queryKey: organizationsPermissions([
					MockDefaultOrganization.id,
					MockOrganization2.id,
				]).queryKey,
				exact: true,
			}),
		);

		await screen.findByText("You don't have permission to view this page");
		expect(screen.queryByLabelText(/display name/i)).toBeNull();
		expect(
			screen.queryByRole("combobox", {
				name: `Organization ${MockOrganization2.display_name}`,
			}),
		).toBeNull();
	});

	it("pins the implicit add organization query param and denies access after permissions refetch", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: false,
			createAnyMCPServerConfig: true,
			updateAnyMCPServerConfig: false,
			deleteAnyMCPServerConfig: false,
		};
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		const checkAuthorization = mockOrganizationPermissions({
			[MockDefaultOrganization.id]: {},
			[MockOrganization2.id]: { create: true },
		});
		checkAuthorization.mockImplementationOnce(async ({ checks }) =>
			organizationPermissionsResponse(
				{
					[MockDefaultOrganization.id]: { create: true },
					[MockOrganization2.id]: { create: true },
				},
				checks,
			),
		);
		const user = userEvent.setup();
		const { queryClient, router } = renderMCPServersRoutes(
			"/ai/settings/mcp-servers/add",
		);

		await user.type(
			await screen.findByLabelText(/display name/i),
			"Draft server",
		);
		await act(() =>
			queryClient.refetchQueries({
				queryKey: organizationsPermissions([
					MockDefaultOrganization.id,
					MockOrganization2.id,
				]).queryKey,
				exact: true,
			}),
		);

		await screen.findByText("You don't have permission to view this page");
		expect(screen.queryByLabelText(/display name/i)).toBeNull();
		expect(
			screen.queryByRole("combobox", {
				name: `Organization ${MockOrganization2.display_name}`,
			}),
		).toBeNull();
		expect(
			new URLSearchParams(router.state.location.search).get(orgSearchParam),
		).toBe(MockDefaultOrganization.name);
	});

	it("preserves entered form values when creating an MCP server fails", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: true,
			createAnyMCPServerConfig: true,
		};
		mockAuthState.organizations = [MockDefaultOrganization];
		mockOrganizationPermissions({
			[MockDefaultOrganization.id]: { view: true, create: true },
		});
		vi.spyOn(API.experimental, "createMCPServerConfig").mockRejectedValue(
			mockApiError({ message: "Invalid client credentials." }),
		);
		const user = userEvent.setup();
		renderMCPServersRoutes("/ai/settings/mcp-servers/add", {
			add: <OrgAdminCanAddMCPServer />,
		});

		await user.type(await screen.findByLabelText(/display name/i), "GitHub");
		await user.type(
			screen.getByLabelText(/server url/i),
			"https://api.githubcopilot.com/mcp/",
		);
		await user.click(screen.getByRole("button", { name: /authentication/i }));
		await user.click(
			screen.getByRole("combobox", { name: /authentication method/i }),
		);
		await user.click(screen.getByRole("option", { name: "OAuth2" }));
		await waitFor(() => {
			expect(screen.queryByRole("option", { name: "OAuth2" })).toBeNull();
		});
		await user.click(
			screen.getByRole("combobox", { name: /client registration/i }),
		);
		await user.click(screen.getByRole("option", { name: "Manual" }));
		await waitFor(() => {
			expect(screen.queryByRole("option", { name: "Manual" })).toBeNull();
		});
		await user.type(screen.getByLabelText(/client id/i), "client-id");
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
		expect(screen.getByLabelText(/display name/i)).toHaveValue("GitHub");
		expect(screen.getByLabelText(/^slug/i)).toHaveValue("github");
		expect(screen.getByLabelText(/server url/i)).toHaveValue(
			"https://api.githubcopilot.com/mcp/",
		);
		expect(screen.getByLabelText(/client id/i)).toHaveValue("client-id");
		expect(screen.getByLabelText(/client secret/i)).toHaveValue("secret");
	});

	it("allows switching from a deep-linked non-creatable organization to a creatable one", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: true,
			createAnyMCPServerConfig: true,
		};
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		mockOrganizationPermissions({
			[MockDefaultOrganization.id]: { view: true, create: true },
			[MockOrganization2.id]: { view: true },
		});
		const user = userEvent.setup();
		renderMCPServersRoutes(
			`/ai/settings/mcp-servers/add?${orgSearchParam}=${MockOrganization2.name}`,
			{ add: <AddDeepLinkedNonCreatableOrganizationCanSwitch /> },
		);

		expect(await screen.findByRole("alert")).toHaveTextContent(
			"You cannot add servers to this organization",
		);
		await user.click(
			screen.getByRole("combobox", {
				name: `Organization ${MockOrganization2.display_name}`,
			}),
		);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockDefaultOrganization.display_name),
			}),
		);

		await screen.findByLabelText(/display name/i);
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("denies access without fetching server details when update org param is unauthorized", async () => {
		mockAuthState.permissions = {
			editDeploymentConfig: false,
			viewAnyMCPServerConfigs: false,
			updateAnyMCPServerConfig: true,
			deleteAnyMCPServerConfig: false,
		};
		mockAuthState.organizations = [MockDefaultOrganization, MockOrganization2];
		mockOrganizationPermissions({
			[MockDefaultOrganization.id]: {},
			[MockOrganization2.id]: { update: true },
		});
		const getServer = vi
			.spyOn(API.experimental, "getMCPServerConfig")
			.mockResolvedValue(MockOrganization2MCPServer);

		renderMCPServersRoutes(
			`/ai/settings/mcp-servers/${MockCoderMCPServer.id}?${orgSearchParam}=${MockDefaultOrganization.name}`,
		);

		await screen.findByText("You don't have permission to view this page");
		expect(screen.queryByLabelText(/display name/i)).toBeNull();
		expect(getServer).not.toHaveBeenCalled();
	});
});
