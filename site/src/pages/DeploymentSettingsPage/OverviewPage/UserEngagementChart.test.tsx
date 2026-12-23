import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./UserEngagementChart.stories";

const { Loaded } = composeStories(stories);

describe("UserEngagementChart", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("announces the focused day and updates the active point on arrow navigation", async () => {
		// Recharts needs nonzero dimensions to map keyboard focus to data points in jsdom.
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
			new DOMRect(0, 0, 800, 256),
		);
		vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(800);
		const user = userEvent.setup();
		render(<Loaded />);

		const chart = await screen.findByRole("group", { name: "User engagement" });
		const liveRegion = screen.getByRole("status");
		screen
			.getByRole("button", { name: "How we calculate engaged users" })
			.focus();
		await user.tab();
		expect(chart).toHaveFocus();
		await waitFor(() => expect(liveRegion).toHaveTextContent(/^140 users /));
		expect(within(chart).getByRole("img")).toHaveAccessibleName(/^140 users, /);

		await user.keyboard("{ArrowRight}");
		await waitFor(() => expect(liveRegion).toHaveTextContent(/^175 users /));
		expect(within(chart).getByRole("img")).toHaveAccessibleName(/^175 users, /);
	});
});
