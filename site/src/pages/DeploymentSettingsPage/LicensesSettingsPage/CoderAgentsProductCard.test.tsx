import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./CoderAgentsProductCard.stories";

const { TooltipInteractions } = composeStories(stories);

describe("CoderAgentsProductCard", () => {
	it("opens the Total Agent Hours tooltip on keyboard focus and dismisses it on Escape", async () => {
		const user = userEvent.setup();
		render(<TooltipInteractions />);
		const trigger = screen.getByRole("button", {
			name: "Total Agent Hours information",
		});

		await user.tab();
		expect(trigger).toHaveFocus();
		await waitFor(() =>
			expect(trigger).toHaveAccessibleDescription(/runtime hours/i),
		);

		await user.keyboard("{Escape}");
		await waitFor(() => expect(trigger).not.toHaveAccessibleDescription());
		expect(trigger).toHaveFocus();
	});
});
