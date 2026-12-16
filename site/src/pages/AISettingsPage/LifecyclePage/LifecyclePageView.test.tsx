import { composeStories } from "@storybook/react-vite";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./LifecyclePageView.stories";

const {
	Default,
	InvalidAutostopMaxDisablesSave,
	InvalidRetentionMinDisablesSave,
} = composeStories(stories);

const getFormForInput = (input: HTMLElement): HTMLFormElement => {
	const form = input.closest("form");
	if (!(form instanceof HTMLFormElement)) {
		throw new Error("Expected input to live inside a form.");
	}
	return form;
};

describe("LifecyclePageView", () => {
	it.each([
		{
			Story: InvalidRetentionMinDisablesSave,
			label: "Conversation retention period in days",
			value: "0",
			expectedError: "Retention period must be at least 1 day.",
		},
		{
			label: "Conversation retention period in days",
			value: "9999",
			expectedError: "Must not exceed 3650 days (~10 years).",
		},
		{
			label: "Auto-archive period in days",
			value: "0",
			expectedError: "Auto-archive period must be at least 1 day.",
		},
		{
			label: "Auto-archive period in days",
			value: "9999",
			expectedError: "Must not exceed 3650 days (~10 years).",
		},
		{
			label: "Chat debug data retention period in days",
			value: "0",
			expectedError: "Debug retention period must be at least 1 day.",
		},
		{
			label: "Chat debug data retention period in days",
			value: "9999",
			expectedError: "Must not exceed 3650 days (~10 years).",
		},
	])(
		"disables Save when $label is set to $value",
		async ({ Story = Default, label, value, expectedError }) => {
			const user = userEvent.setup();
			const props = {
				onSaveRetentionDays: vi.fn(),
				onSaveAutoArchiveDays: vi.fn(),
				onSaveDebugRetentionDays: vi.fn(),
			};
			render(<Story {...props} />);

			const input = screen.getByLabelText(label);
			const form = getFormForInput(input);

			await user.clear(input);
			await user.type(input, value);
			await user.tab();

			const saveButton = within(form).getByRole("button", { name: "Save" });
			await waitFor(() => {
				expect(input).toBeInvalid();
				expect(saveButton).toBeDisabled();
				expect(within(form).getByText(expectedError).textContent).toBe(
					expectedError,
				);
			});
			expect(props.onSaveRetentionDays).not.toHaveBeenCalled();
			expect(props.onSaveAutoArchiveDays).not.toHaveBeenCalled();
			expect(props.onSaveDebugRetentionDays).not.toHaveBeenCalled();
		},
	);

	it("disables Save when autostop fallback exceeds 30 days", async () => {
		const user = userEvent.setup();
		const onSaveWorkspaceTTL = vi.fn();
		render(
			<InvalidAutostopMaxDisablesSave
				onSaveWorkspaceTTL={onSaveWorkspaceTTL}
			/>,
		);

		const input = screen.getByLabelText("Autostop fallback");
		const form = getFormForInput(input);

		await user.clear(input);
		await user.type(input, "721");

		const saveButton = within(form).getByRole("button", { name: "Save" });
		await waitFor(() => {
			expect(input).toBeInvalid();
			expect(saveButton).toBeDisabled();
			expect(
				within(form).getByText(/must not exceed 30 days/i).textContent,
			).toMatch(/must not exceed 30 days/i);
		});
		expect(onSaveWorkspaceTTL).not.toHaveBeenCalled();
	});
});
