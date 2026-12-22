import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import { render } from "#/testHelpers/renderHelpers";
import { docs } from "#/utils/docs";
import * as stories from "./SecuritySettingsPageView.stories";

const { Page } = composeStories(stories);

it("links to security guidance and the browser-only connections section separately", () => {
	render(<Page />);

	expect(screen.getByRole("link", { name: /about security/i })).toHaveAttribute(
		"href",
		docs("/admin/security"),
	);
	expect(
		screen.getByRole("link", {
			name: /about browser-only connections/i,
		}),
	).toHaveAttribute("href", docs("/admin/networking#browser-only-connections"));
});
