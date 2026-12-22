import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import { render } from "#/testHelpers/renderHelpers";
import { docs } from "#/utils/docs";
import * as stories from "./ObservabilitySettingsPageView.stories";

const { OSS } = composeStories(stories);

it("directs OSS admins to the trial and the docs for each observability setting", () => {
	render(<OSS />);

	expect(
		screen.getByRole("link", { name: "Start trial for free" }),
	).toHaveAttribute("href", "/deployment/premium");
	expect(
		screen.getByRole("link", { name: /about audit logging/i }),
	).toHaveAttribute("href", docs("/admin/security/audit-logs"));
	expect(
		screen.getByRole("link", { name: /about monitoring/i }),
	).toHaveAttribute("href", docs("/admin/monitoring"));
});
