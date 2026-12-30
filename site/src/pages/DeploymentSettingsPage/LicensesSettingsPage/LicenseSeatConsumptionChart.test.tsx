import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./LicenseSeatConsumptionChart.stories";

const { Loaded } = composeStories(stories);

afterEach(() => {
	vi.restoreAllMocks();
});

it("identifies the chart to assistive technology and moves focus to the highlighted day", async () => {
	// Recharts needs nonzero dimensions to map keyboard focus to data points in jsdom.
	vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
		new DOMRect(0, 0, 800, 256),
	);
	vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(800);
	const user = userEvent.setup();
	render(<Loaded />);

	const chart = await screen.findByRole("group", {
		name: "License seat consumption",
	});
	await user.tab();
	expect(
		screen.getByRole("button", {
			name: "How we calculate license seat consumption",
		}),
	).toHaveFocus();
	expect(chart).toHaveAttribute("aria-roledescription", "chart");
	await user.tab();
	await waitFor(() =>
		expect(
			within(chart).getByRole("img", { name: /^150 seats, / }),
		).toHaveFocus(),
	);

	await user.keyboard("{ArrowRight}");
	await waitFor(() =>
		expect(
			within(chart).getByRole("img", { name: /^165 seats, / }),
		).toHaveFocus(),
	);
});
