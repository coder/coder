import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./LicenseBannerView.stories";

const { AIGovernanceNearLimit } = composeStories(stories);

it("links the AI Governance seat advisory to the sales inbox", () => {
	render(<AIGovernanceNearLimit />);

	expect(
		screen.getByRole("link", { name: /contact sales@coder\.com/i }),
	).toHaveAttribute("href", "mailto:sales@coder.com");
});
