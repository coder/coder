import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, spyOn } from "storybook/test";
import { API } from "#/api/api";
import { chatCostTreeKey } from "#/api/queries/chats";
import { preferenceSettingsKey } from "#/api/queries/users";
import type * as TypesGen from "#/api/typesGenerated";
import {
	MockChat,
	MockChatDiffStatus,
	MockChatMessage,
} from "#/testHelpers/chatEntities";
import {
	MockUserPreferenceSettings,
	MockWorkspace,
	MockWorkspaceAgent,
	mockApiError,
} from "#/testHelpers/entities";
import { withDashboardProvider } from "#/testHelpers/storybook";
import { createChatStore } from "./ChatConversation/chatStore";
import { ChatOverviewCard } from "./ChatOverviewCard";

const mockCost: TypesGen.ChatCost = {
	chat_id: MockChat.id,
	total_cost_micros: 1_250_000,
	request_count: 8,
	unpriced_request_count: 0,
};

const createStore = () => {
	const store = createChatStore();
	store.upsertDurableMessages([MockChatMessage]);
	return store;
};

const mockPullRequestsFirstPreferences: TypesGen.UserPreferenceSettings = {
	...MockUserPreferenceSettings,
	chat_overview_section_order: [
		"pull_requests",
		"repositories",
		"subagents",
		"attachments",
	],
};

/** The status does not depend on the clock. */
const mockWorkspaceWithoutDeadline: TypesGen.Workspace = {
	...MockWorkspace,
	latest_build: { ...MockWorkspace.latest_build, deadline: undefined },
};

const meta: Meta<typeof ChatOverviewCard> = {
	title: "pages/AgentsPage/ChatOverviewCard",
	component: ChatOverviewCard,
	decorators: [
		withDashboardProvider,
		// The card hangs below the top bar's bottom edge, at its right side.
		(Story) => (
			<div className="relative h-0 w-96">
				<Story />
			</div>
		),
	],
	parameters: {
		features: ["aibridge"] satisfies TypesGen.FeatureName[],
		queries: [
			{ key: chatCostTreeKey(MockChat.id), data: mockCost },
			{ key: preferenceSettingsKey, data: MockUserPreferenceSettings },
		],
	},
	args: {
		chat: { ...MockChat, diff_statuses: [MockChatDiffStatus] },
		workspace: mockWorkspaceWithoutDeadline,
		workspaceAgent: MockWorkspaceAgent,
		isWorkspaceError: false,
		repositories: new Map([
			[
				"/home/coder/coder",
				{
					repo_root: "/home/coder/coder",
					branch: "main",
					unified_diff: "+added\n-removed\n",
				},
			],
		]),
		hasMoreMessages: false,
		onOpenTarget: fn(),
	},
	render: (args) => <ChatOverviewCard {...args} store={createStore()} />,
};

export default meta;
type Story = StoryObj<typeof ChatOverviewCard>;

export const Default: Story = {};

/** The earlier attachments failed to load: Attachments shows the error and a retry. */
export const EarlierAttachmentsError: Story = {
	args: { hasMoreMessages: true },
	beforeEach: () => {
		spyOn(API.experimental, "getChatAttachments").mockRejectedValue(
			mockApiError({ message: "Failed to get chat attachments." }),
		);
	},
};

/** The user's saved order puts Pull requests first. */
export const SavedSectionOrder: Story = {
	parameters: {
		queries: [
			{ key: chatCostTreeKey(MockChat.id), data: mockCost },
			{
				key: preferenceSettingsKey,
				data: mockPullRequestsFirstPreferences,
			},
		],
	},
};
