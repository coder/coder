import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import { CONTACT_SALES_LINK } from "#/modules/licenses/trialLicense";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./PremiumPageView.stories";
import { TrialActivePanel } from "./TrialActivePanel";

const { TrialExpiryUnavailable } = composeStories(stories);

describe("TrialActivePanel", () => {
	it.each([undefined, 0, -3])(
		"omits the remaining-days heading when daysRemaining is %s",
		(daysRemaining) => {
			render(<TrialExpiryUnavailable trialDaysRemaining={daysRemaining} />);

			expect(
				screen.getByRole("link", { name: "Contact sales" }),
			).toHaveAttribute("href", CONTACT_SALES_LINK);
			expect(screen.queryByRole("heading")).toBeNull();
			expect(screen.queryByText(/remaining/i)).toBeNull();
			expect(screen.queryByText(/NaN|undefined|-3/)).toBeNull();
		},
	);

	it.each([
		{ daysRemaining: 1, expected: "1 day remaining" },
		{ daysRemaining: 23, expected: "23 days remaining" },
	])(
		"formats the heading for $daysRemaining day(s) remaining",
		({ daysRemaining, expected }) => {
			render(<TrialActivePanel daysRemaining={daysRemaining} />);

			expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
				expected,
			);
		},
	);
});
