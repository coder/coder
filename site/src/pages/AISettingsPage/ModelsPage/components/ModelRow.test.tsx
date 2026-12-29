import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ModelRow.stories";

const { WithoutProviderForcesDisabled } = composeStories(stories);

describe("ModelRow", () => {
	it("opens the model from its name link but not from the Unavailable badge", async () => {
		const user = userEvent.setup();
		const { router } = render(
			<WithoutProviderForcesDisabled link="/models/claude" />,
		);

		const notice = screen.getByRole("button", { name: "Unavailable" });
		await user.tab();
		await user.tab();
		expect(notice).toHaveFocus();
		expect(notice).toHaveAccessibleDescription(/provider .* has been deleted/i);

		await user.keyboard("{Enter}");
		expect(router.state.location.pathname).toBe("/");

		await user.tab({ shift: true });
		await user.keyboard("{Enter}");
		expect(router.state.location.pathname).toBe("/models/claude");
	});
});
