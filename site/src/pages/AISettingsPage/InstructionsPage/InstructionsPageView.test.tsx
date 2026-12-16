import { composeStories } from "@storybook/react-vite";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import * as stories from "./InstructionsPageView.stories";

const {
	Default,
	SystemPromptSaveErrorThenCancel,
	PlanModeInstructionsSaveError,
} = composeStories(stories);

const mockDefaultSystemPrompt = "You are Coder, an AI coding assistant.";

const createResetSpies = () => ({
	onResetSystemPromptSave: vi.fn(),
	onResetPlanModeInstructionsSave: vi.fn(),
});

describe("InstructionsPageView", () => {
	it("opens and closes the default prompt preview with Escape and enables Save on toggle", async () => {
		const user = userEvent.setup();
		render(
			<Default
				systemPromptData={{
					system_prompt: "Always use TypeScript for code examples.",
					include_default_system_prompt: true,
					default_system_prompt: mockDefaultSystemPrompt,
				}}
			/>,
		);

		const toggle = screen.getByRole("switch", {
			name: "Include Coder Agents default system prompt",
		});
		expect(toggle).toBeChecked();
		expect(screen.getByLabelText("Additional system instructions")).toHaveValue(
			"Always use TypeScript for code examples.",
		);

		await user.click(screen.getByRole("button", { name: "View prompt" }));
		await screen.findByRole("dialog");
		expect(screen.getByRole("dialog")).toHaveTextContent(
			mockDefaultSystemPrompt,
		);

		await user.keyboard("{Escape}");
		await waitFor(() => {
			expect(screen.queryByRole("dialog")).toBeNull();
		});

		const saveButton = screen.getByRole("button", { name: "Save" });
		expect(saveButton).toBeDisabled();

		await user.click(toggle);
		await waitFor(() => {
			expect(toggle).not.toBeChecked();
			expect(saveButton).toBeEnabled();
		});
	});

	it("resets dirty edits and save errors when Cancel is clicked", async () => {
		const user = userEvent.setup();
		const props = createResetSpies();
		render(<SystemPromptSaveErrorThenCancel {...props} />);

		const textarea = screen.getByLabelText("Additional system instructions");
		await user.type(textarea, " edited");
		expect(textarea).toHaveValue("Baseline system prompt. edited");

		const cancelButton = screen.getByRole("button", { name: "Cancel" });
		await waitFor(() => {
			expect(cancelButton).toBeEnabled();
		});
		await user.click(cancelButton);

		expect(props.onResetSystemPromptSave).toHaveBeenCalledTimes(1);
		expect(props.onResetPlanModeInstructionsSave).toHaveBeenCalledTimes(1);
		await waitFor(() => {
			expect(textarea).toHaveValue("Baseline system prompt.");
		});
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
		"enables Cancel while keeping Save disabled and resets errors on $name",
		async ({ Story, isSaveSystemPromptError }) => {
			const user = userEvent.setup();
			const props = createResetSpies();
			render(
				<Story {...props} isSaveSystemPromptError={isSaveSystemPromptError} />,
			);

			const cancelButton = screen.getByRole("button", { name: "Cancel" });
			const saveButton = screen.getByRole("button", { name: "Save" });

			expect(cancelButton).toBeEnabled();
			expect(saveButton).toBeDisabled();

			await user.click(cancelButton);

			expect(props.onResetSystemPromptSave).toHaveBeenCalledTimes(1);
			expect(props.onResetPlanModeInstructionsSave).toHaveBeenCalledTimes(1);
		},
	);

	it("resyncs system prompt to refreshed server value when Cancel is clicked after partial save failure", async () => {
		const user = userEvent.setup();

		const RefetchHarness: React.FC = () => {
			const [systemPromptValue, setSystemPromptValue] = useState("Old");
			return (
				<>
					<button type="button" onClick={() => setSystemPromptValue("New")}>
						Simulate system prompt refetch
					</button>
					<PlanModeInstructionsSaveError
						systemPromptData={{
							system_prompt: systemPromptValue,
							include_default_system_prompt: false,
							default_system_prompt: mockDefaultSystemPrompt,
						}}
						planModeInstructionsData={{
							plan_mode_instructions: "Baseline plan mode guidance.",
						}}
					/>
				</>
			);
		};

		render(<RefetchHarness />);

		const systemTextarea = screen.getByLabelText(
			"Additional system instructions",
		);
		const planTextarea = screen.getByLabelText(
			"Additional plan mode instructions",
		);
		expect(systemTextarea).toHaveValue("Old");
		expect(planTextarea).toHaveValue("Baseline plan mode guidance.");

		await user.type(planTextarea, " edited");
		await user.click(
			screen.getByRole("button", { name: "Simulate system prompt refetch" }),
		);

		const cancelButton = screen.getByRole("button", { name: "Cancel" });
		await waitFor(() => {
			expect(cancelButton).toBeEnabled();
		});
		await user.click(cancelButton);

		await waitFor(() => {
			expect(systemTextarea).toHaveValue("New");
			expect(planTextarea).toHaveValue("Baseline plan mode guidance.");
		});
	});
});
