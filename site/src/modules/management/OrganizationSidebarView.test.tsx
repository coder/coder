import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import {
	MockNoOrganizationPermissions,
	MockNoPermissions,
	MockOrganization,
	MockOrganization2,
	MockOrganizationPermissions,
	MockPermissions,
} from "#/testHelpers/entities";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { OrganizationSidebarView } from "./OrganizationSidebarView";

const renderSidebar = (permissions = MockPermissions) => {
	const router = createMemoryRouter(
		[
			{
				path: "/organizations/:organization/*",
				element: (
					<OrganizationSidebarView
						activeOrganization={MockOrganization}
						orgPermissions={MockOrganizationPermissions}
						organizations={[MockOrganization, MockOrganization2]}
						permissions={permissions}
					/>
				),
			},
		],
		{ initialEntries: [`/organizations/${MockOrganization.name}`] },
	);

	renderWithRouter(router);
	return router;
};

describe("OrganizationSidebarView", () => {
	it("navigates to the selected organization", async () => {
		const user = userEvent.setup();
		const router = renderSidebar();

		await user.click(screen.getByRole("button", { name: /My Organization/ }));
		await user.click(
			await screen.findByRole("option", { name: /My Organization 2/ }),
		);

		expect(router.state.location.pathname).toBe(
			`/organizations/${MockOrganization2.name}`,
		);
	});

	it("navigates to organization creation when permitted", async () => {
		const user = userEvent.setup();
		const router = renderSidebar({
			...MockNoPermissions,
			createOrganization: true,
		});

		await user.click(screen.getByRole("button", { name: /My Organization/ }));
		await user.click(
			await screen.findByRole("option", { name: "Create organization" }),
		);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe("/organizations/new"),
		);
	});

	it("navigates to groups when the organization grants view permission", async () => {
		const user = userEvent.setup();
		const router = createMemoryRouter(
			[
				{
					path: "/organizations/:organization/*",
					element: (
						<OrganizationSidebarView
							activeOrganization={MockOrganization}
							orgPermissions={{
								...MockNoOrganizationPermissions,
								viewGroups: true,
							}}
							organizations={[MockOrganization]}
							permissions={MockNoPermissions}
						/>
					),
				},
			],
			{ initialEntries: [`/organizations/${MockOrganization.name}`] },
		);
		renderWithRouter(router);

		await user.click(await screen.findByRole("link", { name: "Groups" }));

		expect(router.state.location.pathname).toBe(
			`/organizations/${MockOrganization.name}/groups`,
		);
	});
});
