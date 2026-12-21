import { screen } from "@testing-library/react";
import { MockPermissions } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { docs } from "#/utils/docs";
import { CreateOrganizationPageView } from "./CreateOrganizationPageView";

it("links to organization documentation and the trial from the paywall", () => {
	render(
		<CreateOrganizationPageView
			isEntitled={false}
			permissions={MockPermissions}
		/>,
	);

	expect(screen.getByRole("link", { name: /^View docs/ })).toHaveAttribute(
		"href",
		docs("/admin/users/organizations"),
	);
	expect(
		screen.getByRole("link", { name: "Start trial for free" }),
	).toHaveAttribute("href", "/deployment/premium");
});
