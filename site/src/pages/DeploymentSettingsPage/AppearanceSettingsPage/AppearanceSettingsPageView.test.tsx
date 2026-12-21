import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import { render } from "#/testHelpers/renderHelpers";
import { docs } from "#/utils/docs";
import * as stories from "./AppearanceSettingsPageView.stories";

const { NotEntitled } = composeStories(stories);

it("directs admins without an appearance entitlement to the trial and appearance docs", () => {
	render(<NotEntitled />);

	expect(
		screen.getByRole("link", { name: "Start trial for free" }),
	).toHaveAttribute("href", "/deployment/premium");
	expect(screen.getByRole("link", { name: /^View docs/i })).toHaveAttribute(
		"href",
		docs("/admin/setup/appearance"),
	);
});
