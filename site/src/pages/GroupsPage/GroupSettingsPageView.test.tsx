import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { maxAIBudgetDollars } from "#/modules/groups";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { docs } from "#/utils/docs";
import * as stories from "./GroupSettingsPageView.stories";

const {
	AIBudgetAboveMaximum,
	AIBudgetDisabled,
	AIBudgetUncapped,
	WithAIBudget,
} = composeStories(stories);

describe("GroupSettingsPageView", () => {
	it.each([
		{ Story: WithAIBudget, budget: "1000" },
		{ Story: AIBudgetDisabled, budget: "0" },
		{ Story: AIBudgetUncapped, budget: "" },
	])(
		"saves the existing per-member budget: $budget",
		async ({ Story, budget }) => {
			const user = userEvent.setup();
			const onSubmit = vi.fn();
			renderComponent(<Story onSubmit={onSubmit} />);

			await user.click(screen.getByRole("button", { name: "Save" }));

			await waitFor(() =>
				expect(onSubmit).toHaveBeenCalledWith(
					expect.objectContaining({ monthly_budget_per_member: budget }),
					expect.anything(),
				),
			);
		},
	);

	it("links to the documentation for effective group budget resolution", () => {
		renderComponent(<AIBudgetUncapped />);

		expect(screen.getByRole("link", { name: /^View docs/ })).toHaveAttribute(
			"href",
			docs("/ai-governance/control/cost-controls#effective-group-resolution"),
		);
	});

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
