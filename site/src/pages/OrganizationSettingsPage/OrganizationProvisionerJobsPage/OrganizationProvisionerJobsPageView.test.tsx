import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import {
	MockFoundation,
	MockFoundationRunningApplyBuild,
	MockOrganization,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import OrganizationProvisionerJobsPageView from "./OrganizationProvisionerJobsPageView";

describe("OrganizationProvisionerJobsPageView", () => {
	it("cancels a foundation build with its foundation and build IDs", async () => {
		const canceledBuilds: { foundationId: string; buildId: string }[] = [];
		server.use(
			http.patch(
				"/api/experimental/foundations/:foundationId/builds/:buildId/cancel",
				({ params }) => {
					canceledBuilds.push({
						foundationId: String(params.foundationId),
						buildId: String(params.buildId),
					});
					return HttpResponse.json({ message: "Canceling." });
				},
			),
		);
		const user = userEvent.setup();
		render(
			<OrganizationProvisionerJobsPageView
				jobs={[MockFoundationRunningApplyBuild.job]}
				organization={MockOrganization}
				error={undefined}
				filter={{ status: "", ids: "" }}
				onRetry={vi.fn()}
				onFilterChange={vi.fn()}
			/>,
		);

		await user.click(await screen.findByRole("button", { name: "Cancel job" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Confirm" }));

		await waitFor(() =>
			expect(canceledBuilds).toEqual([
				{
					foundationId: MockFoundation.id,
					buildId: MockFoundationRunningApplyBuild.id,
				},
			]),
		);
	});
});
