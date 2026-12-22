import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./PremiumPageView.stories";

const { LicenseActive, TrialActive } = composeStories(stories);

it("directs active trial users to contact sales", () => {
	render(<TrialActive />);

	expect(screen.getByRole("link", { name: /contact sales/i })).toHaveAttribute(
		"href",
		"https://coder.com/contact/sales",
	);
});

it("directs users with an installed license to license settings", () => {
	render(<LicenseActive />);

	expect(screen.getByRole("link", { name: "View licenses" })).toHaveAttribute(
		"href",
		"/deployment/licenses",
	);
});
