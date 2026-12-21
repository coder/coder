import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./JobRow.stories";

const { Close } = composeStories(stories);

describe("JobRow", () => {
	it("keeps keyboard focus on the job toggle through expansion and collapse", async () => {
		const user = userEvent.setup();
		render(<Close />);

		await user.tab();
		await user.keyboard("{Enter}");
		expect(screen.getByRole("button", { name: /hide/i })).toHaveFocus();

		await user.keyboard(" ");
		expect(screen.getByRole("button", { name: /show more/i })).toHaveFocus();
	});
});
