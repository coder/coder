import { composeStories } from "@storybook/react-vite";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockAIBridgeThread } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./SessionThreadsPageView.stories";

const { Default } = composeStories(stories);

describe("SessionThreadsPageView", () => {
	it("debounces thread and network call filtering in the tab order and restores it on clear", async ({
		onTestFinished,
	}) => {
		vi.useFakeTimers();
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		const mockDeployThread = {
			...MockAIBridgeThread,
			id: "thread-2",
			prompt: "Deploy the service to production",
		};
		renderComponent(
			<Default threads={[MockAIBridgeThread, mockDeployThread]} />,
		);

		const input = screen.getByRole("textbox", {
			name: /search session events/i,
		});
		const calls = screen.getByRole("button", { name: /Network calls/i });
		const firstCall = /api\.github\.com\/repos\/coder\/coder/i;
		await act(() => user.type(input, "deploy"));
		await act(() => vi.advanceTimersByTimeAsync(499));
		calls.focus();
		await user.tab();
		expect(screen.getByRole("button", { name: firstCall })).toHaveFocus();

		await act(() => vi.advanceTimersByTimeAsync(1));
		await act(() =>
			user.click(screen.getByRole("button", { name: /Agentic loop/i })),
		);
		await user.tab();
		expect(
			screen.getByRole("button", { name: /Tool call list_directory/i }),
		).toHaveFocus();
		await user.tab({ shift: true });
		expect(
			screen.getByRole("button", { name: /prompt: Deploy/i }),
		).toHaveFocus();

		await act(() => user.clear(input));
		await act(() => user.type(input, "npmjs.org"));
		await act(() => vi.advanceTimersByTimeAsync(500));
		calls.focus();
		await user.tab();
		expect(
			screen.getByRole("button", { name: /registry\.npmjs\.org\/lodash/i }),
		).toHaveFocus();

		await act(() => user.clear(input));
		await act(() => vi.advanceTimersByTimeAsync(500));
		calls.focus();
		await user.tab();
		expect(screen.getByRole("button", { name: firstCall })).toHaveFocus();
	});
});
