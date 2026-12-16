import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockProvisionerJob } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./JobRow.stories";

const { Close } = composeStories(stories);

describe("JobRow", () => {
	it("expands and collapses job details when toggled", async () => {
		const user = userEvent.setup();
		render(<Close />);

		expect(screen.queryByText(MockProvisionerJob.id)).toBeNull();

		await user.click(screen.getByRole("button", { name: /show more/i }));
		expect(screen.getByText(MockProvisionerJob.id)).toHaveTextContent(
			MockProvisionerJob.id,
		);

		await user.click(screen.getByRole("button", { name: /hide/i }));
		expect(screen.queryByText(MockProvisionerJob.id)).toBeNull();
		expect(
			screen.getByRole("button", { name: /show more/i }),
		).toHaveAccessibleName(/show more/i);
	});
});
