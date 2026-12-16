import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./CreateEditRolePageView.stories";

const { Create } = composeStories(stories);

describe("CreateEditRolePageView", () => {
	it("toggles advanced permissions visibility with the switch", async () => {
		const user = userEvent.setup();
		render(<Create />);

		expect(screen.queryByRole("checkbox", { name: "api_key" })).toBeNull();

		const showSwitch = screen.getByRole("switch", {
			name: "Show advanced permissions",
		});
		expect(showSwitch).not.toBeChecked();
		await user.click(showSwitch);

		const hideSwitch = screen.getByRole("switch", {
			name: "Hide advanced permissions",
		});
		expect(hideSwitch).toBeChecked();
		expect(screen.getByRole("checkbox", { name: "api_key" })).not.toBeChecked();

		await user.click(hideSwitch);

		expect(
			screen.getByRole("switch", { name: "Show advanced permissions" }),
		).not.toBeChecked();
		expect(screen.queryByRole("checkbox", { name: "api_key" })).toBeNull();
	});
});
