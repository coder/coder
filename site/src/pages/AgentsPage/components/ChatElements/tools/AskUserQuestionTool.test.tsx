import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import { describe, expect, it, vi } from "vitest";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { AskUserQuestionTool } from "./AskUserQuestionTool";
import * as stories from "./AskUserQuestionTool.stories";

const {
	InteractiveSingleQuestion,
	InteractiveSingleQuestionOther,
	SubmittedWizard,
} = composeStories(stories);

const renderQuestion = (Story: typeof InteractiveSingleQuestion) => {
	const onSubmitAnswer = vi.fn().mockResolvedValue(undefined);
	render(
		<QueryClientProvider client={createTestQueryClient()}>
			<Story onSendAskUserQuestionResponse={onSubmitAnswer} />
		</QueryClientProvider>,
	);
	return onSubmitAnswer;
};

const singleQuestion = [
	{
		header: "Implementation Approach",
		question: "How should we structure the database migration?",
		options: [
			{
				label: "Single migration",
				description: "Apply all changes in one migration.",
			},
			{
				label: "Incremental migrations",
				description:
					"Split into multiple sequential migrations. More flexible rollback.",
			},
		],
	},
];

const renderAskUserQuestion = (
	props: Partial<React.ComponentProps<typeof AskUserQuestionTool>> = {},
) => {
	const onSubmitAnswer = vi.fn().mockResolvedValue(undefined);
	render(
		<QueryClientProvider client={createTestQueryClient()}>
			<AskUserQuestionTool
				questions={singleQuestion}
				status="completed"
				isError={false}
				isChatCompleted
				isLatestAskUserQuestion
				onSubmitAnswer={onSubmitAnswer}
				{...props}
			/>
		</QueryClientProvider>,
	);
	return { onSubmitAnswer };
};

describe("AskUserQuestionTool", () => {
	it("allows retrying the same answer after submission fails", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = vi
			.fn()
			.mockRejectedValue(new Error("Failed to send."));

		renderAskUserQuestion({ onSubmitAnswer });

		const submitButton = screen.getByRole("button", { name: "Submit" });
		await user.click(submitButton);
		await screen.findByRole("alert");
		await user.click(submitButton);

		expect(onSubmitAnswer).toHaveBeenCalledTimes(2);
		expect(onSubmitAnswer).toHaveBeenNthCalledWith(1, "Single migration");
		expect(onSubmitAnswer).toHaveBeenNthCalledWith(2, "Single migration");
	});

	it("submits the selected single-question option and clears the interactive form", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = renderQuestion(InteractiveSingleQuestion);

		const submitButton = screen.getByRole("button", { name: "Submit" });
		expect(submitButton).toBeEnabled();
		expect(screen.getAllByRole("radio")).toHaveLength(3);

		await user.click(screen.getByRole("radio", { name: /single migration/i }));
		expect(submitButton).toBeEnabled();
		await user.click(submitButton);

		expect(onSubmitAnswer).toHaveBeenCalledWith("Single migration");
		expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
		expect(screen.queryAllByRole("radio")).toHaveLength(0);
	});

	it("focuses the Other input, disables Submit until text is entered, and submits the prefixed answer", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = renderQuestion(InteractiveSingleQuestionOther);

		const submitButton = screen.getByRole("button", { name: "Submit" });
		await user.click(screen.getByRole("radio", { name: /^other/i }));

		const otherInput = screen.getByRole("textbox", { name: /other response/i });
		expect(otherInput).toHaveFocus();
		expect(submitButton).toBeDisabled();

		await user.type(otherInput, "Use a canary rollout");
		expect(submitButton).toBeEnabled();

		await user.click(submitButton);
		expect(onSubmitAnswer).toHaveBeenCalledWith("Other: Use a canary rollout");
	});

	it("supports keyboard navigation and Enter submission across radio options", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = renderQuestion(InteractiveSingleQuestion);

		const firstRadio = screen.getByRole("radio", { name: /single migration/i });
		const secondRadio = screen.getByRole("radio", {
			name: /incremental migrations/i,
		});
		const submitButton = screen.getByRole("button", { name: "Submit" });

		expect(firstRadio).toBeChecked();

		await user.tab();
		expect(firstRadio).toHaveFocus();

		await user.keyboard("{ArrowDown}");
		expect(secondRadio).toHaveFocus();

		await user.keyboard(" ");
		expect(secondRadio).toBeChecked();

		await user.tab();
		expect(submitButton).toHaveFocus();

		await user.keyboard("{Enter}");
		expect(onSubmitAnswer).toHaveBeenCalledWith("Incremental migrations");
	});

	it("supports selecting Other via keyboard and submitting with Enter", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = renderQuestion(InteractiveSingleQuestion);

		const firstRadio = screen.getByRole("radio", { name: /single migration/i });
		const secondRadio = screen.getByRole("radio", {
			name: /incremental migrations/i,
		});
		const otherRadio = screen.getByRole("radio", { name: /^other/i });
		const submitButton = screen.getByRole("button", { name: "Submit" });

		expect(firstRadio).toBeChecked();

		await user.tab();
		expect(firstRadio).toHaveFocus();

		await user.keyboard("{ArrowDown}");
		expect(secondRadio).toHaveFocus();

		await user.keyboard("{ArrowDown}");
		expect(otherRadio).toHaveFocus();

		await user.keyboard(" ");
		expect(otherRadio).toBeChecked();
		expect(submitButton).toBeDisabled();

		const otherInput = screen.getByPlaceholderText("Describe another answer");
		expect(otherInput).toHaveFocus();

		await user.type(otherInput, "Custom approach");
		expect(submitButton).toBeEnabled();

		await user.keyboard("{Enter}");
		expect(onSubmitAnswer).toHaveBeenCalledWith("Other: Custom approach");
	});

	it("formats and submits multi-question wizard answers and removes wizard controls", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = renderQuestion(SubmittedWizard);

		await user.click(
			screen.getByRole("radio", { name: /incremental migrations/i }),
		);
		await user.click(screen.getByRole("button", { name: "Next" }));
		await user.click(screen.getByRole("radio", { name: /small beta/i }));
		await user.click(screen.getByRole("button", { name: "Submit" }));

		const expectedResponse = [
			"1. Implementation Approach: Incremental migrations",
			"2. Release Plan: Small beta",
		].join("\n");
		expect(onSubmitAnswer).toHaveBeenCalledWith(expectedResponse);
		expect(screen.queryAllByRole("radio")).toHaveLength(0);
		expect(screen.queryByRole("button", { name: "Next" })).toBeNull();
		expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
		expect(
			screen.getByText("Submitted answer").nextElementSibling,
		).toHaveTextContent(expectedResponse, { normalizeWhitespace: false });
	});
});
