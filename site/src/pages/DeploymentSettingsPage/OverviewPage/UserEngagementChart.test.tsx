import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./UserEngagementChart.stories";

const { Loaded } = composeStories(stories);

describe("UserEngagementChart", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("moves focus to the highlighted day and follows arrow navigation", async () => {
		// Recharts needs nonzero dimensions to map keyboard focus to data points in jsdom.
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
			new DOMRect(0, 0, 800, 256),
		);
		vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(800);
		const user = userEvent.setup();
		render(<Loaded />);

		await screen.findByRole("group", { name: "User engagement" });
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
