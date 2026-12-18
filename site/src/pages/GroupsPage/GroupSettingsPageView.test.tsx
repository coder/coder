import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { maxAIBudgetDollars } from "#/modules/groups";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./GroupSettingsPageView.stories";

const { AIBudgetAboveMaximum } = composeStories(stories);

describe("GroupSettingsPageView", () => {
	it("blocks saving when the AI budget exceeds the maximum", async () => {
		const user = userEvent.setup();
		const onSubmit = vi.fn();

		renderComponent(<AIBudgetAboveMaximum onSubmit={onSubmit} />);

		const input = screen.getByLabelText("Monthly limit per member");
		await user.type(input, String(maxAIBudgetDollars + 1));
		await user.tab();

		await waitFor(() => expect(input).toBeInvalid());
		const save = screen.getByRole("button", { name: "Save" });
		await user.click(save);
		expect(onSubmit).not.toHaveBeenCalled();

		await user.clear(input);
		await user.type(input, String(maxAIBudgetDollars));
		await user.click(save);
		await waitFor(() =>
			expect(onSubmit).toHaveBeenCalledWith(
				expect.objectContaining({
					monthly_budget_per_member: String(maxAIBudgetDollars),
				}),
				expect.anything(),
			),
		);
		expect(onSubmit).toHaveBeenCalledTimes(1);
	});
});
