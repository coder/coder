import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { GroupAIBudget, UserAIBudgetOverride } from "#/api/typesGenerated";
import { maxAIBudgetDollars } from "#/modules/groups";
import {
	MockGroup,
	MockGroup2,
	MockUserMember,
	mockAxiosError,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./UserAIBudgetOverrideDialog.stories";

const {
	Uncapped,
	WithOverride,
	SubmitRequiresValueOrUncheck,
	SubmitBlockedAboveMaximum,
} = composeStories(stories);

const mockOverride: UserAIBudgetOverride = {
	user_id: MockUserMember.id,
	group_id: MockGroup2.id,
	spend_limit_micros: 12_000_000_000,
	created_at: "2026-01-01T00:00:00Z",
	updated_at: "2026-01-01T00:00:00Z",
};

const mockGroupBudget: GroupAIBudget = {
	group_id: MockGroup.id,
	spend_limit_micros: 5_000_000_000,
	created_at: "2026-01-01T00:00:00Z",
	updated_at: "2026-01-01T00:00:00Z",
};

const notFoundError = () =>
	mockAxiosError({ status: 404, message: "not found" });

const mockBudgetQueries = ({
	override = mockOverride,
	groupBudget = mockGroupBudget,
}: {
	override?: UserAIBudgetOverride | null;
	groupBudget?: GroupAIBudget | null;
} = {}) => {
	const overrideSpy = vi.spyOn(API, "getUserAIBudgetOverride");
	if (override === null) {
		overrideSpy.mockRejectedValue(notFoundError());
	} else {
		overrideSpy.mockResolvedValue(override);
	}

	vi.spyOn(API, "getGroups").mockResolvedValue([MockGroup, MockGroup2]);

	const groupBudgetSpy = vi.spyOn(API, "getGroupAIBudget");
	if (groupBudget === null) {
		groupBudgetSpy.mockRejectedValue(notFoundError());
	} else {
		groupBudgetSpy.mockResolvedValue(groupBudget);
	}
};

describe("UserAIBudgetOverrideDialog", () => {
	it("seeds an uncapped override empty and validates only after blur", async () => {
		const user = userEvent.setup();
		mockBudgetQueries({ override: null, groupBudget: null });
		render(<Uncapped />);

		const checkbox = await screen.findByRole("checkbox");
		expect(checkbox).not.toBeChecked();

		await user.click(checkbox);

		const budgetInput = screen.getByLabelText("Custom monthly budget");
		expect(budgetInput).toHaveValue(null);
		expect(budgetInput).toHaveAttribute("aria-invalid", "false");
		expect(
			screen.queryByText("A $0 limit disables AI access for this member."),
		).toBeNull();
		expect(screen.getByRole("button", { name: "Update" })).toBeDisabled();

		await user.click(budgetInput);
		await user.tab();

		expect(budgetInput).toHaveAttribute("aria-invalid", "true");
		expect(budgetInput).toHaveAccessibleDescription(
			"Enter an amount between 0 and $1,000,000.",
		);
	});

	it("filters assigned groups by search and submits the selected group", async () => {
		const user = userEvent.setup();
		const upsertSpy = vi
			.spyOn(API, "upsertUserAIBudgetOverride")
			.mockResolvedValue({ ...mockOverride, group_id: MockGroup.id });
		mockBudgetQueries();
		render(<WithOverride />);

		await user.click(
			await screen.findByRole("button", { name: "Budget assigned to" }),
		);
		await user.type(await screen.findByPlaceholderText("Search..."), "front");

		const matchingOption = await screen.findByRole("option", {
			name: /Front-End \(default\)/,
		});
		expect(screen.queryByRole("option", { name: /developer/ })).toBeNull();

		await user.click(matchingOption);

		expect(
			screen.getByRole("button", { name: "Budget assigned to" }),
		).toHaveTextContent("Front-End (default)");

		await user.click(screen.getByRole("button", { name: "Update" }));
		await waitFor(() =>
			expect(upsertSpy).toHaveBeenCalledWith(MockUserMember.id, {
				group_id: MockGroup.id,
				spend_limit_micros: mockOverride.spend_limit_micros,
			}),
		);
	});

	it("requires a valid budget or unchecking the override to submit", async () => {
		const user = userEvent.setup();
		mockBudgetQueries();
		render(<SubmitRequiresValueOrUncheck />);

		const budgetInput = await screen.findByLabelText("Custom monthly budget");
		const updateButton = screen.getByRole("button", { name: "Update" });
		expect(updateButton).toBeEnabled();

		await user.clear(budgetInput);
		await user.tab();
		expect(budgetInput).toHaveAttribute("aria-invalid", "true");
		expect(updateButton).toBeDisabled();

		await user.type(budgetInput, "25");
		expect(budgetInput).toHaveAttribute("aria-invalid", "false");
		expect(updateButton).toBeEnabled();

		await user.clear(budgetInput);
		expect(updateButton).toBeDisabled();

		await user.click(screen.getByRole("checkbox"));
		expect(updateButton).toBeEnabled();
	});

	it("allows the maximum budget and blocks submitting above it", async () => {
		const user = userEvent.setup();
		mockBudgetQueries();
		render(<SubmitBlockedAboveMaximum />);

		const budgetInput = await screen.findByLabelText("Custom monthly budget");
		const updateButton = screen.getByRole("button", { name: "Update" });

		await user.clear(budgetInput);
		await user.type(budgetInput, String(maxAIBudgetDollars));
		expect(updateButton).toBeEnabled();

		await user.clear(budgetInput);
		await user.type(budgetInput, String(maxAIBudgetDollars + 1));
		await user.tab();
		expect(budgetInput).toHaveAttribute("aria-invalid", "true");
		expect(updateButton).toBeDisabled();
	});
});
