import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ProvisionerRow.stories";

const { Close } = composeStories(stories);

describe("ProvisionerRow", () => {
	it("keeps keyboard focus on the provisioner toggle through expansion and collapse", async () => {
		const user = userEvent.setup();
		render(<Close />);

		await user.tab();
		await user.keyboard("{Enter}");
		expect(screen.getByRole("button", { name: /hide/i })).toHaveFocus();

		await user.keyboard(" ");
		expect(screen.getByRole("button", { name: /show more/i })).toHaveFocus();
	});
});
