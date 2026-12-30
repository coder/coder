import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./UserEngagementChart.stories";

const { Loaded } = composeStories(stories);

describe("UserEngagementChart", () => {
	beforeEach(() => {
		// Recharts renders nothing, and maps no keyboard focus to data points,
		// without nonzero dimensions in jsdom.
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
			new DOMRect(0, 0, 800, 256),
		);
		vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(800);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("names the chart with its date range and a keyboard hint", async () => {
		render(<Loaded />);

		await screen.findByRole("group", {
			name: "User engagement chart. Daily engaged users from Jan 1 to Jan 7, 2024. Use the left and right arrow keys to view each day. A data table is below the chart.",
		});
	});

	it("names the year of both dates when the range crosses years", async () => {
		render(
			<Loaded
				data={[
					{ date: "12/31/2023", users: 100 },
					{ date: "1/1/2024", users: 120 },
				]}
			/>,
		);

		await screen.findByRole("group", {
			name: /^User engagement chart\. Daily engaged users from Dec 31, 2023 to Jan 1, 2024\./,
		});
	});

	it("moves focus to the highlighted day and follows arrow navigation", async () => {
		const user = userEvent.setup();
		render(<Loaded />);

		await screen.findByRole("group", { name: /^User engagement chart\./ });
		screen
			.getByRole("button", { name: "How we calculate engaged users" })
			.focus();
		await user.tab();
		await waitFor(() =>
			expect(screen.getByRole("img", { name: /^140 users, / })).toHaveFocus(),
		);

		await user.keyboard("{ArrowRight}");
		await waitFor(() =>
			expect(screen.getByRole("img", { name: /^175 users, / })).toHaveFocus(),
		);
	});
});
