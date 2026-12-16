import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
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
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import AddMCPServerPage from "./AddMCPServerPage/AddMCPServerPage";
import MCPServersPage from "./MCPServersPage";
import * as stories from "./MCPServersPage.stories";
import { orgSearchParam } from "./organizationParam";
import { MockCoderMCPServer, MockGitHubMCPServer } from "./testFixtures";
import UpdateMCPServerPage from "./UpdateMCPServerPage/UpdateMCPServerPage";

const { ListUsesDefaultOrganization, OrgAdminCanViewMCPServers } =
	composeStories(stories);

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

	it("opens servers in the authorized organization when an update-only admin requests an unauthorized org", async () => {
		vi.spyOn(API, "checkAuthorization").mockImplementation(
			mcpPermissions({
				[MockOrganization2.id]: ["update"],
			}),
		);
		const getServers = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockResolvedValue([MockOrganization2MCPServer]);
		const getServer = vi
			.spyOn(API.experimental, "getMCPServerConfig")
			.mockResolvedValue(MockOrganization2MCPServer);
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
});
