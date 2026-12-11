import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { AIBridgeSessionThreadsResponse } from "#/api/typesGenerated";
import {
	MockAIBridgeSessionNetworkCalls,
	MockAIBridgeThread,
	MockSession,
} from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { SessionThreadsPageView } from "./SessionThreadsPageView";

const mockSession: AIBridgeSessionThreadsResponse = {
	id: MockSession.id,
	initiator: MockSession.initiator,
	providers: MockSession.providers,
	organizations: [],
	models: MockSession.models,
	metadata: MockSession.metadata,
	started_at: MockSession.started_at,
	ended_at: MockSession.ended_at,
	token_usage_summary: {
		input_tokens: 1234,
		output_tokens: 4321,
		cache_read_input_tokens: 980,
		cache_write_input_tokens: 120,
		metadata: {},
		cost_micros: 1_250_000,
		has_unpriced_usage: false,
	},
	network_calls: { total: 4, blocked: 2 },
	network_call_logs: MockAIBridgeSessionNetworkCalls,
	threads: [MockAIBridgeThread],
};

describe("SessionThreadsPageView", () => {
	it("debounces search input to filter threads and network calls and restores on clear", async () => {
		const user = userEvent.setup();
		renderComponent(
			<SessionThreadsPageView
				session={mockSession}
				threads={[
					MockAIBridgeThread,
					{
						...MockAIBridgeThread,
						id: "thread-2",
						prompt: "Deploy the service to production",
						agentic_actions: [],
					},
				]}
				loading={false}
				hasNextPage={false}
				isFetchingNextPage={false}
				onFetchNextPage={vi.fn()}
				isAISessionsEnabled
				isAISessionsEntitled
				showOrganizations={false}
				onBackClicked={vi.fn()}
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
