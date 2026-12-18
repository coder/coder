import { act, screen, waitFor } from "@testing-library/react";
import { Outlet } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { MockChat } from "#/testHelpers/chatEntities";
import {
	MockUserChatCompactionThresholds,
	MockUserPreferenceSettings,
} from "#/testHelpers/entities";
import {
	flushLayout,
	scrollByWheel,
	setupMessageScrollerLayout,
	VisibleRows,
	visibleRowsAfterLayout,
} from "#/testHelpers/messageScrollerLayout";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { MessageScroller } from "#/vendor/message-scroller";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import {
	agentChatViewFixtureID as AGENT_ID,
	buildAgentChatViewProps,
	buildLongConversation,
	buildStoreWithMessages,
} from "../components/ChatConversation/storyFixtures";
import { AgentChatPageView } from "./AgentChatPageView";

const buildViewProps = buildAgentChatViewProps.bind(null, vi.fn);

const outletContext: Partial<AgentsPageOutletContext> = {
	chatErrorReasons: {},
	setChatErrorReason: vi.fn(),
	clearChatErrorReason: vi.fn(),
	onChatReady: vi.fn(),
	isSidebarCollapsed: false,
	onToggleSidebarCollapsed: vi.fn(),
	onExpandSidebar: vi.fn(),
};

const renderView = (element: React.ReactElement) =>
	renderWithAuth(<Outlet context={outletContext} />, {
		path: "/agents",
		route: `/agents/${AGENT_ID}`,
		children: [
			{
				path: ":agentId",
				element: (
					<MessageScroller.Provider autoScroll defaultScrollPosition="end">
						<VisibleRows />
						{element}
					</MessageScroller.Provider>
				),
			},
		],
	});

describe("AgentChatPageView scrolling and pagination", () => {
	setupMessageScrollerLayout({ rowHeight: () => 80 });

	beforeEach(() => {
		vi.spyOn(API.experimental, "getChat").mockResolvedValue({
			...MockChat,
			id: AGENT_ID,
		});
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			canShareChat: false,
		});
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		vi.spyOn(
			API.experimental,
			"getUserChatCompactionThresholds",
		).mockResolvedValue(MockUserChatCompactionThresholds);
		vi.spyOn(API, "getWorkspaces").mockResolvedValue({
			workspaces: [],
			count: 0,
		});
	});

	it("loads earlier messages when reaching the start and preserves anchor position", async () => {
		const messages = buildLongConversation(AGENT_ID, 40);
		const store = buildStoreWithMessages(messages.slice(10));
		const onFetchMoreMessages = vi.fn();

		renderView(
			<AgentChatPageView
				{...buildViewProps({
					store,
					hasMoreMessages: true,
					onFetchMoreMessages,
				})}
			/>,
		);

		const scrollerViewport = await screen.findByRole("region", {
			name: "Messages",
		});
		await flushLayout();
		expect(onFetchMoreMessages).not.toHaveBeenCalled();

		scrollByWheel(-scrollerViewport.scrollHeight);
		await flushLayout();

		await waitFor(() => {
			expect(onFetchMoreMessages).toHaveBeenCalledTimes(1);
		});

		const reading = await visibleRowsAfterLayout();
		expect(reading[0]).toBe("message:11");

		act(() => store.upsertDurableMessages(messages.slice(0, 10)));
		expect(await visibleRowsAfterLayout()).toEqual(reading);
		scrollByWheel(-scrollerViewport.scrollHeight);
		expect((await visibleRowsAfterLayout())[0]).toBe("message:1");
	});
});
