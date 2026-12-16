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

describe("UserAIBudgetOverrideDialog", () => {
	beforeEach(() => {
		vi.spyOn(API, "getGroups").mockResolvedValue([MockGroup, MockGroup2]);
		vi.spyOn(API, "getUserAIBudgetOverride").mockResolvedValue(mockOverride);
		vi.spyOn(API, "getGroupAIBudget").mockResolvedValue(mockGroupBudget);
	});

	it("seeds an uncapped override empty and validates only after blur", async () => {
		const user = userEvent.setup();
		const notFound = mockAxiosError({ status: 404, message: "not found" });
		vi.mocked(API.getUserAIBudgetOverride).mockRejectedValue(notFound);
		vi.mocked(API.getGroupAIBudget).mockRejectedValue(notFound);
		render(<Uncapped />);

		const checkbox = await screen.findByRole("checkbox");
		expect(checkbox).not.toBeChecked();

		await user.click(checkbox);

		const budgetInput = screen.getByLabelText("Custom monthly budget");
		expect(budgetInput).toHaveValue(null);
		expect(budgetInput).toBeValid();
		expect(screen.getByRole("button", { name: "Update" })).toBeDisabled();

		await user.click(budgetInput);
		await user.tab();

		expect(budgetInput).toBeInvalid();
	});

	it("filters assigned groups by search and submits the selected group", async () => {
		const user = userEvent.setup();
		const upsertSpy = vi
			.spyOn(API, "upsertUserAIBudgetOverride")
			.mockResolvedValue({ ...mockOverride, group_id: MockGroup.id });
		render(<WithOverride />);

		await user.click(
			await screen.findByRole("button", { name: "Budget assigned to" }),
		);
		await user.type(await screen.findByRole("combobox"), "front{Enter}");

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
		const remove = vi
			.spyOn(API, "deleteUserAIBudgetOverride")
			.mockResolvedValue(undefined);
		render(<SubmitRequiresValueOrUncheck />);

		const budgetInput = await screen.findByLabelText("Custom monthly budget");
		const updateButton = screen.getByRole("button", { name: "Update" });
		expect(updateButton).toBeEnabled();

		await user.clear(budgetInput);
		await user.tab();
		expect(budgetInput).toBeInvalid();
		expect(updateButton).toBeDisabled();

		await user.type(budgetInput, "25");
		expect(budgetInput).toBeValid();
		expect(updateButton).toBeEnabled();

		await user.clear(budgetInput);
		expect(updateButton).toBeDisabled();

		await user.click(screen.getByRole("checkbox"));
		await user.click(updateButton);
		await waitFor(() => expect(remove).toHaveBeenCalledWith(MockUserMember.id));
	});

	it("allows the maximum budget and blocks submitting above it", async () => {
		const user = userEvent.setup();
		render(<SubmitBlockedAboveMaximum />);

		const budgetInput = await screen.findByLabelText("Custom monthly budget");
		const updateButton = screen.getByRole("button", { name: "Update" });

		await user.clear(budgetInput);
		await user.type(budgetInput, String(maxAIBudgetDollars));
		expect(updateButton).toBeEnabled();

		await user.clear(budgetInput);
		await user.type(budgetInput, String(maxAIBudgetDollars + 1));
		await user.tab();
		expect(budgetInput).toBeInvalid();
		expect(updateButton).toBeDisabled();
	});
});
