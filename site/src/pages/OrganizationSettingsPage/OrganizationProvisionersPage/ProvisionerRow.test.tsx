import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockProvisioner } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ProvisionerRow.stories";

const { Close } = composeStories(stories);

describe("ProvisionerRow", () => {
	it("expands and collapses provisioner details when toggled", async () => {
		const user = userEvent.setup();
		render(<Close />);

		expect(screen.queryByText(MockProvisioner.created_at)).toBeNull();

		await user.click(screen.getByRole("button", { name: /show more/i }));
		expect(screen.getByText(MockProvisioner.created_at)).toHaveTextContent(
			MockProvisioner.created_at,
		);

		await user.click(screen.getByRole("button", { name: /hide/i }));
		expect(screen.queryByText(MockProvisioner.created_at)).toBeNull();
		expect(
			screen.getByRole("button", { name: /show more/i }),
		).toHaveAccessibleName(/show more/i);
	});
});
