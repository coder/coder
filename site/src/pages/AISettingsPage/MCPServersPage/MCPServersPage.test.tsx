import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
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
import { MockCoderMCPServer } from "./testFixtures";
import UpdateMCPServerPage from "./UpdateMCPServerPage/UpdateMCPServerPage";

const { ListUsesDefaultOrganization, OrgAdminCanViewMCPServers } =
	composeStories(stories);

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
});
