import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
	MockChat,
	MockChatDiffStatus,
	mockChatCost,
} from "#/testHelpers/chatEntities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import {
	getPersistedCollapsedSections,
	savePersistedCollapsedSections,
} from "../utils/overviewCardStorage";
import { createChatStore } from "./ChatConversation/chatStore";
import { ChatOverviewCard, getOverviewCost } from "./ChatOverviewCard";

const renderOverviewCard = () =>
	renderWithAuth(
		<ChatOverviewCard
			id="overview"
			chat={{ ...MockChat, diff_statuses: [MockChatDiffStatus] }}
			store={createChatStore()}
			workspace={undefined}
			workspaceAgent={undefined}
			isWorkspaceUnavailable={false}
			repositories={
				new Map([
					[
						"/home/coder/coder",
						{
							repo_root: "/home/coder/coder",
							branch: "main",
							unified_diff: "+added\n",
						},
					],
				])
			}
			hasMoreMessages={false}
			onOpenTarget={vi.fn()}
		/>,
	);

describe("getOverviewCost", () => {
	const cost = mockChatCost("root", 1_250_000);

	it.each([
		{
			name: "AI Gateway is off",
			showCost: false,
			data: cost,
			isError: false,
			expected: undefined,
		},
		{
			name: "the request is pending",
			showCost: true,
			data: undefined,
			isError: false,
			expected: undefined,
		},
		{
			name: "the request failed",
			showCost: true,
			data: undefined,
			isError: true,
			expected: "unavailable",
		},
		{
			name: "a refetch failed",
			showCost: true,
			data: cost,
			isError: true,
			expected: cost,
		},
		{
			name: "the chat has no requests",
			showCost: true,
			data: { ...cost, request_count: 0 },
			isError: false,
			expected: undefined,
		},
	])(
		"returns $expected when $name",
		({ showCost, data, isError, expected }) => {
			expect(getOverviewCost(showCost, { data, isError })).toEqual(expected);
		},
	);
});

describe("ChatOverviewCard collapsed sections", () => {
	afterEach(() => {
		localStorage.clear();
	});

	it("remembers a section collapsed from its heading for this chat", async () => {
		const user = userEvent.setup();
		renderOverviewCard();

		await user.click(
			await screen.findByRole("button", { name: "Repositories" }),
		);
		expect(getPersistedCollapsedSections(MockChat.id)).toEqual([
			"repositories",
		]);

		await user.click(screen.getByRole("button", { name: "Repositories" }));
		expect(getPersistedCollapsedSections(MockChat.id)).toEqual([]);
	});

	it("collapses the section it shows expanded after another tab collapsed it", async () => {
		const user = userEvent.setup();
		renderOverviewCard();
		const heading = await screen.findByRole("button", {
			name: "Repositories",
		});
		savePersistedCollapsedSections(MockChat.id, ["repositories"]);

		await user.click(heading);

		expect(getPersistedCollapsedSections(MockChat.id)).toEqual([
			"repositories",
		]);
	});
});
