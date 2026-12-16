import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockAIBridgeThread } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./SessionThreadsPageView.stories";

const { Default } = composeStories(stories);

describe("SessionThreadsPageView", () => {
	it("debounces search input to filter threads and network calls and restores on clear", async () => {
		const user = userEvent.setup();
		renderComponent(
			<Default
				threads={[
					MockAIBridgeThread,
					{
						...MockAIBridgeThread,
						id: "thread-2",
						prompt: "Deploy the service to production",
						agentic_actions: [],
					},
				]}
			/>,
		);

		const input = screen.getByRole("textbox", {
			name: /search session events/i,
		});
		const promptTexts = () =>
			within(screen.getByRole("list", { name: "Threads" }))
				.queryAllByRole("listitem")
				.map((item) => item.textContent);

		expect(promptTexts()).toHaveLength(2);
		expect(
			screen.queryByText("Summarize the project structure"),
		).not.toBeNull();
		expect(
			screen.queryByText("Deploy the service to production"),
		).not.toBeNull();

		await user.type(input, "deploy");
		await waitFor(() => {
			expect(promptTexts()).toHaveLength(1);
			expect(screen.queryByText("Summarize the project structure")).toBeNull();
		});
		expect(screen.queryByRole("list", { name: "Threads" })).toHaveTextContent(
			"Deploy the service to production",
		);

		await user.clear(input);
		await user.type(input, "npmjs.org");
		await screen.findByRole("button", { name: "1 match" });
		screen.getByRole("button", { name: /registry\.npmjs\.org\/lodash/i });
		expect(
			screen.queryByRole("button", {
				name: /api\.github\.com\/repos\/coder\/coder/i,
			}),
		).toBeNull();

		await user.clear(input);
		await waitFor(() => {
			expect(
				screen.queryByRole("button", { name: "Network calls (4)" }),
			).not.toBeNull();
			expect(promptTexts()).toHaveLength(2);
			expect(
				screen.queryByText("Summarize the project structure"),
			).not.toBeNull();
		});
	});
});
