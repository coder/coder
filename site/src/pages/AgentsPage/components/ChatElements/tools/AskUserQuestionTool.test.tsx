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

const questions = [
	{
		header: "Implementation Approach",
		question: "How should we structure the database migration?",
		options: [
			{
				label: "Single migration",
				description: "Apply all changes in one migration.",
			},
		],
	},
];

describe("AskUserQuestionTool", () => {
	it("submits an option without a description as its label", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = vi.fn();

		render(
			<QueryClientProvider client={createTestQueryClient()}>
				<AskUserQuestionTool
					questions={[
						{
							...questions[0],
							options: [
								...questions[0].options,
								{ label: "Incremental migrations" },
							],
						},
					]}
					status="completed"
					isError={false}
					isChatCompleted
					isLatestAskUserQuestion
					onSubmitAnswer={onSubmitAnswer}
				/>
			</QueryClientProvider>,
		);

		await user.click(
			screen.getByRole("radio", { name: "Incremental migrations" }),
		);
		await user.click(screen.getByRole("button", { name: "Submit" }));

		expect(onSubmitAnswer).toHaveBeenCalledExactlyOnceWith(
			"Incremental migrations",
		);
	});

	it("allows retrying the same answer after submission fails", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = vi
			.fn()
			.mockRejectedValue(new Error("Failed to send."));

		render(
			<QueryClientProvider client={createTestQueryClient()}>
				<AskUserQuestionTool
					questions={questions}
					status="completed"
					isError={false}
					isChatCompleted
					isLatestAskUserQuestion
					onSubmitAnswer={onSubmitAnswer}
				/>
			</QueryClientProvider>,
		);

		const submitButton = screen.getByRole("button", { name: "Submit" });
		await user.click(submitButton);
		await screen.findByRole("alert");
		await user.click(submitButton);

		expect(onSubmitAnswer).toHaveBeenCalledTimes(2);
		expect(onSubmitAnswer).toHaveBeenNthCalledWith(1, "Single migration");
		expect(onSubmitAnswer).toHaveBeenNthCalledWith(2, "Single migration");
	});

	it("submits the selected single-question option instead of the default", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = renderQuestion(InteractiveSingleQuestion);

		await user.click(
			screen.getByRole("radio", { name: /incremental migrations/i }),
		);
		await user.click(screen.getByRole("button", { name: "Submit" }));

		expect(onSubmitAnswer).toHaveBeenCalledExactlyOnceWith(
			"Incremental migrations",
		);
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
		expect(onSubmitAnswer).toHaveBeenCalledExactlyOnceWith(
			"Other: Use a canary rollout",
		);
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
		expect(onSubmitAnswer).toHaveBeenCalledExactlyOnceWith(
			"Incremental migrations",
		);
	});

	it("supports selecting Other via keyboard and submitting with Enter", async () => {
		const user = userEvent.setup();
		const onSubmitAnswer = renderQuestion(InteractiveSingleQuestion);

		const otherRadio = screen.getByRole("radio", { name: /^other/i });
		const submitButton = screen.getByRole("button", { name: "Submit" });

		await user.tab();
		await user.keyboard("{ArrowDown}{ArrowDown}");
		expect(otherRadio).toHaveFocus();

		await user.keyboard(" ");
		expect(otherRadio).toBeChecked();
		expect(submitButton).toBeDisabled();

		const otherInput = screen.getByRole("textbox", { name: /other response/i });
		expect(otherInput).toHaveFocus();

		await user.keyboard("Custom approach");
		expect(submitButton).toBeEnabled();

		await user.keyboard("{Enter}");
		expect(onSubmitAnswer).toHaveBeenCalledExactlyOnceWith(
			"Other: Custom approach",
		);
	});

	it("formats and submits multi-question wizard answers", async () => {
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
		expect(onSubmitAnswer).toHaveBeenCalledExactlyOnceWith(expectedResponse);
	});
});
