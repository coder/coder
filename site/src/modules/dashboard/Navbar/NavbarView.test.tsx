import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import type { Permissions } from "#/modules/permissions";
import { AISettingsIndexRedirect } from "#/pages/AISettingsPage/AISettingsIndexRedirect";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockDefaultOrganization,
	MockEntitlements,
	MockNoPermissions,
	MockUserMember,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { NavbarView } from "./NavbarView";

let permissions: Permissions = MockNoPermissions;

vi.mock("#/hooks/useAuthenticated", () => ({
	useAuthenticated: () => ({
		user: MockUserMember,
		permissions,
	}),
}));

const dashboardValue = {
	entitlements: MockEntitlements,
	experiments: [],
	appearance: MockAppearanceConfig,
	buildInfo: MockBuildInfo,
	organizations: [MockDefaultOrganization],
	showOrganizations: false,
	canViewOrganizationSettings: false,
};

describe("NavbarView AI settings redirect", () => {
	beforeEach(() => {
		permissions = MockNoPermissions;
	});

	it.each<{
		label: string;
		permissionOverrides: Permissions;
		expectedPath: string;
		expectedHeading: string;
	}>([
		{
			label: "template update-only admin",
			permissionOverrides: {
				...MockNoPermissions,
				updateAnyTemplate: true,
			},
			expectedPath: "/ai/settings/templates",
			expectedHeading: "Templates",
		},
		{
			label: "MCP update-only admin",
			permissionOverrides: {
				...MockNoPermissions,
				updateAnyMCPServerConfig: true,
			},
			expectedPath: "/ai/settings/mcp-servers",
			expectedHeading: "MCP servers",
		},
		{
			label: "MCP delete-only admin",
			permissionOverrides: {
				...MockNoPermissions,
				deleteAnyMCPServerConfig: true,
			},
			expectedPath: "/ai/settings/mcp-servers",
			expectedHeading: "MCP servers",
		},
		{
			label: "MCP create-only admin",
			permissionOverrides: {
				...MockNoPermissions,
				createAnyMCPServerConfig: true,
			},
			expectedPath: "/ai/settings/mcp-servers/add",
			expectedHeading: "Add MCP server",
		},
	])(
		"routes a $label from Admin settings -> AI to $expectedPath",
		async ({ permissionOverrides, expectedPath, expectedHeading }) => {
			permissions = permissionOverrides;
			vi.spyOn(API.experimental, "getChatModels").mockRejectedValue({
				isAxiosError: true,
				response: { status: 403 },
			});
			vi.spyOn(API, "getInboxNotifications").mockResolvedValue({
				notifications: [],
				unread_count: 0,
			});

			const router = createMemoryRouter(
				[
					{
						path: "/",
						element: (
							<DashboardContext value={dashboardValue}>
								<NavbarView
									user={MockUserMember}
									adminPermissions={{ canViewAISettings: true }}
									canCreateChat={false}
									canViewLicenses={false}
									supportLinks={[]}
									onSignOut={vi.fn()}
								/>
							</DashboardContext>
						),
					},
					{
						path: "/ai/settings",
						element: (
							<DashboardContext value={dashboardValue}>
								<AISettingsIndexRedirect />
							</DashboardContext>
						),
					},
					{ path: expectedPath, element: <h1>{expectedHeading}</h1> },
				],
				{ initialEntries: ["/"] },
			);

			renderWithRouter(router);

			const user = userEvent.setup();
			await user.click(screen.getByRole("button", { name: "Admin settings" }));
			const aiLink = screen.getByRole("menuitem", { name: "AI" });
			expect(aiLink).toHaveAttribute("href", "/ai/settings");

			await user.click(aiLink);
			await screen.findByRole("heading", { name: expectedHeading });
			expect(router.state.location.pathname).toBe(expectedPath);
		},
	);
});
