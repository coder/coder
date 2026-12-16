import { composeStories } from "@storybook/react-vite";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./InstructionsPageView.stories";

const {
	Default,
	SystemPromptSaveErrorThenCancel,
	PlanModeInstructionsSaveError,
} = composeStories(stories);

const createResetSpies = () => ({
	onResetSystemPromptSave: vi.fn(),
	onResetPlanModeInstructionsSave: vi.fn(),
});

describe("InstructionsPageView", () => {
	it("dismisses the prompt preview with Escape and saves the toggle without changing instructions", async () => {
		const user = userEvent.setup();
		const onSaveSystemPrompt = vi.fn();
		render(<Default onSaveSystemPrompt={onSaveSystemPrompt} />);

		await user.click(screen.getByRole("button", { name: "View prompt" }));
		expect(
			screen.getByRole("dialog", { name: "Default system prompt" }),
		).toHaveFocus();
		await user.keyboard("{Escape}");
		await user.click(
			screen.getByRole("switch", {
				name: "Include Coder Agents default system prompt",
			}),
		);
		await user.click(screen.getByRole("button", { name: "Save" }));
		await waitFor(() =>
			expect(onSaveSystemPrompt).toHaveBeenCalledWith({
				system_prompt: "Always explain tradeoffs before proposing a change.",
				include_default_system_prompt: false,
			}),
		);
	});

	it("resets dirty edits and save errors when Cancel is clicked", async () => {
		const user = userEvent.setup();
		const props = createResetSpies();
		render(<SystemPromptSaveErrorThenCancel {...props} />);

		const textarea = screen.getByLabelText("Additional system instructions");
		await user.type(textarea, " edited");
		expect(textarea).toHaveValue("Baseline system prompt. edited");
		await user.click(screen.getByRole("button", { name: "Cancel" }));

		expect(props.onResetSystemPromptSave).toHaveBeenCalledTimes(1);
		expect(props.onResetPlanModeInstructionsSave).toHaveBeenCalledTimes(1);
		expect(textarea).toHaveValue("Baseline system prompt.");
	});

	it.each([
		{
			name: "system prompt save error",
			Story: Default,
			isSaveSystemPromptError: true,
		},
		{
			name: "plan mode instructions save error",
			Story: PlanModeInstructionsSaveError,
			isSaveSystemPromptError: false,
		},
		{
			name: "both save errors",
			Story: PlanModeInstructionsSaveError,
			isSaveSystemPromptError: true,
		},
	])(
		"allows only Cancel to reset a clean form with $name",
		async ({ Story, isSaveSystemPromptError }) => {
			const user = userEvent.setup();
			const props = createResetSpies();
			render(
				<Story {...props} isSaveSystemPromptError={isSaveSystemPromptError} />,
			);

			await user.click(screen.getByRole("button", { name: "Save" }));
			expect(props.onResetSystemPromptSave).not.toHaveBeenCalled();
			expect(props.onResetPlanModeInstructionsSave).not.toHaveBeenCalled();
			await user.click(screen.getByRole("button", { name: "Cancel" }));
			expect(props.onResetSystemPromptSave).toHaveBeenCalledTimes(1);
			expect(props.onResetPlanModeInstructionsSave).toHaveBeenCalledTimes(1);
		},
	);

	it("preserves edits until Cancel restores the refreshed prompt and original plan after a partial save", async () => {
		const user = userEvent.setup();
		const props = {
			systemPromptData: {
				system_prompt: "Old",
				include_default_system_prompt: false,
				default_system_prompt: "Default",
			},
			planModeInstructionsData: {
				plan_mode_instructions: "Baseline plan mode guidance.",
			},
		};
		const { rerender } = render(<PlanModeInstructionsSaveError {...props} />);
		const systemTextarea = screen.getByLabelText(
			"Additional system instructions",
		);
		const planTextarea = screen.getByLabelText(
			"Additional plan mode instructions",
		);
		await user.type(planTextarea, " edited");
		rerender(
			<PlanModeInstructionsSaveError
				{...props}
				systemPromptData={{ ...props.systemPromptData, system_prompt: "New" }}
			/>,
		);
		expect(systemTextarea).toHaveValue("Old");
		expect(planTextarea).toHaveValue("Baseline plan mode guidance. edited");

		await user.click(screen.getByRole("button", { name: "Cancel" }));
		expect(systemTextarea).toHaveValue("New");
		expect(planTextarea).toHaveValue("Baseline plan mode guidance.");
	});
});
