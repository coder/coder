import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import {
	MockOrganization,
	MockOrganizationPermissions,
	MockPermissions,
} from "#/testHelpers/entities";
import { MockFoundationApplyBuild } from "#/testHelpers/foundations";
import { renderWithOrganizationSettingsLayout } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import OrganizationProvisionerJobsPage from "./OrganizationProvisionerJobsPage";

describe("OrganizationProvisionerJobsPage", () => {
	it("goes to a foundation job's builds by its foundation's ID", async () => {
		const organizationPermissions = {
			...MockOrganizationPermissions,
			viewFoundations: true,
		};
		server.use(
			http.get("/api/v2/experiments", () => HttpResponse.json(["foundations"])),
			http.post("/api/v2/authcheck", () =>
				HttpResponse.json({
					...MockPermissions,
					...Object.fromEntries(
						Object.entries(organizationPermissions).map(([key, value]) => [
							`${MockOrganization.id}.${key}`,
							value,
						]),
					),
				}),
			),
			http.get("/api/v2/organizations/:organization/provisionerjobs", () =>
				HttpResponse.json([MockFoundationApplyBuild.job]),
			),
		);
		const user = userEvent.setup();
		const { router } = renderWithOrganizationSettingsLayout(
			<OrganizationProvisionerJobsPage />,
			{
				route: `/organizations/${MockOrganization.name}/provisioner-jobs`,
				path: "/organizations/:organization/provisioner-jobs",
				extraRoutes: [
					{
						path: "/foundations/:organization/:foundation/builds",
						element: <div />,
					},
				],
			},
		);

		await user.click(
			await screen.findByRole("link", {
				name: MockFoundationApplyBuild.job.metadata.foundation_name,
			}),
		);

		await waitFor(() =>
			expect(router.state.location.pathname).toBe(
				`/foundations/${MockOrganization.name}/${MockFoundationApplyBuild.job.metadata.foundation_id}/builds`,
			),
		);
	});
});
