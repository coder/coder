import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./ModelRow.stories";

const { WithoutProviderForcesDisabled } = composeStories(stories);

describe("ModelRow", () => {
	it("activates the row on Enter but not when the Unavailable badge has focus", async () => {
		const user = userEvent.setup();
		const onClick = vi.fn();

		renderComponent(<WithoutProviderForcesDisabled onClick={onClick} />);

		const notice = screen.getByRole("button", { name: "Unavailable" });
		await user.tab();
		await user.tab();
		expect(notice).toHaveFocus();
		expect(notice).toHaveAccessibleDescription(/provider .* has been deleted/i);

		await user.keyboard("{Enter}");
		expect(onClick).not.toHaveBeenCalled();

		await user.tab({ shift: true });
		await user.keyboard("{Enter}");
		expect(onClick).toHaveBeenCalledOnce();
	});
});
