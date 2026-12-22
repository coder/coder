import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./CreateEditRolePageView.stories";

const { Create } = composeStories(stories);

describe("CreateEditRolePageView", () => {
	it("submits an advanced permission after hiding the advanced controls", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();
		render(<Create onSubmit={onSubmit} />);

		await user.type(screen.getByLabelText(/^Name/), "auditor");
		const toggle = screen.getByRole("switch", {
			name: "Show advanced permissions",
		});
		await user.click(toggle);
		expect(toggle).toBeChecked();
		await user.click(screen.getByRole("checkbox", { name: "api_key:read" }));
		await user.click(toggle);
		expect(toggle).not.toBeChecked();

		await user.click(
			screen.getByRole("button", { name: "Create custom role" }),
		);
		await waitFor(() =>
			expect(onSubmit).toHaveBeenCalledWith(
				expect.objectContaining({
					organization_permissions: [
						{ resource_type: "api_key", action: "read", negate: false },
					],
				}),
				expect.anything(),
			),
		);
	});
});
