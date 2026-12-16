import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./ModelRow.stories";

const { WithoutProviderForcesDisabled } = composeStories(stories);

describe("ModelRow", () => {
	it("focuses the Unavailable badge tooltip and does not invoke row onClick on Enter", async () => {
		const user = userEvent.setup();
		const onClick = vi.fn();

		renderComponent(<WithoutProviderForcesDisabled onClick={onClick} />);

		const notice = screen.getByRole("button", { name: "Unavailable" });
		notice.focus();
		expect(notice).toHaveFocus();
		const tooltip = await screen.findByRole("tooltip");
		expect(tooltip).toHaveTextContent(
			"The provider connected to this model has been deleted.",
		);

		await user.keyboard("{Enter}");
		expect(onClick).not.toHaveBeenCalled();
	});
});
