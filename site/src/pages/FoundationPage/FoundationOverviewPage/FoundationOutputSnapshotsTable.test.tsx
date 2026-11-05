import { screen } from "@testing-library/react";
import { linkToFoundationBuild } from "#/modules/navigation";
import {
	MockDefaultOrganization,
	MockFoundation,
	MockFoundationOutputSnapshots,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { FoundationOutputSnapshotsTable } from "./FoundationOutputSnapshotsTable";

describe("FoundationOutputSnapshotsTable", () => {
	it("links each snapshot to the Apply that published it", () => {
		render(
			<FoundationOutputSnapshotsTable
				organizationName={MockDefaultOrganization.name}
				foundation={MockFoundation}
				snapshots={MockFoundationOutputSnapshots}
			/>,
		);

		for (const snapshot of MockFoundationOutputSnapshots) {
			const link = screen.getByRole("link", {
				name: `Build #${snapshot.build_number}`,
			});
			expect(link).toHaveAttribute(
				"href",
				linkToFoundationBuild(
					MockDefaultOrganization.name,
					MockFoundation.name,
					snapshot.build_number,
				),
			);
		}
	});
});
