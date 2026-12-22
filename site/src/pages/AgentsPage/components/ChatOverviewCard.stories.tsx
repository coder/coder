import type { Meta, StoryObj } from "@storybook/react-vite";
import { useEffect } from "react";
import { useQueryClient } from "react-query";
import { fn, spyOn } from "storybook/test";
import { API } from "#/api/api";
import { chatAutomationsForChatKey } from "#/api/queries/chatAutomations";
import { chatCostTreeKey } from "#/api/queries/chats";
import { preferenceSettingsKey } from "#/api/queries/users";
import type * as TypesGen from "#/api/typesGenerated";
import {
	MockChat,
	MockChatAutomation,
	MockChatDiffStatus,
	MockChatFileMetadata,
	MockChatMessage,
} from "#/testHelpers/chatEntities";
import {
	MockUserOwner,
	MockUserPreferenceSettings,
	MockWorkspace,
	MockWorkspaceAgent,
	mockApiError,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { createChatStore } from "./ChatConversation/chatStore";
import { ChatOverviewCard } from "./ChatOverviewCard";

const mockCost: TypesGen.ChatCost = {
	chat_id: MockChat.id,
	total_cost_micros: 1_250_000,
	request_count: 8,
	unpriced_request_count: 0,
};

const createStore = (messages: TypesGen.ChatMessage[] = [MockChatMessage]) => {
	const store = createChatStore();
	store.upsertDurableMessages(messages);
	return store;
};

const mockEvictedUploadMessage: TypesGen.ChatMessage = {
	...MockChatMessage,
	id: 1,
	content: [
		{
			type: "file",
			media_type: "application/pdf",
			name: "evicted-upload.pdf",
			file_id: "evicted-upload-file",
		},
	],
};

const mockUploadMessage: TypesGen.ChatMessage = {
	...MockChatMessage,
	id: 2,
	created_by: MockUserOwner.id,
	content: [
		{
			type: "file",
			media_type: "application/pdf",
			name: "upload.pdf",
			file_id: "upload-file",
		},
	],
};

const mockAgentReportMessage: TypesGen.ChatMessage = {
	...MockChatMessage,
	id: 3,
	role: "assistant",
	content: [
		{
			type: "file",
			media_type: "application/pdf",
			name: "report.pdf",
			file_id: "report-file",
		},
	],
};

const mockGitWatcher: React.ComponentProps<
	typeof ChatOverviewCard
>["gitWatcher"] = {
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
};

const meta: Meta<typeof ChatOverviewCard> = {
	title: "pages/AgentsPage/ChatOverviewCard",
	component: ChatOverviewCard,
	decorators: [
		withAuthProvider,
		withDashboardProvider,
		// The positioned parent's height limits the card's.
		(Story) => (
			<div className="relative h-screen w-80">
				<Story />
			</div>
		),
	],
	parameters: {
		user: MockUserOwner,
		features: ["aibridge"] satisfies TypesGen.FeatureName[],
		queries: [
			{ key: chatCostTreeKey(MockChat.id), data: mockCost },
			{ key: preferenceSettingsKey, data: MockUserPreferenceSettings },
		],
	},
	args: {
		chat: { ...MockChat, diff_statuses: [MockChatDiffStatus] },
		// Without a deadline, the status does not depend on the current time.
		workspace: {
			...MockWorkspace,
			latest_build: { ...MockWorkspace.latest_build, deadline: undefined },
		},
		workspaceAgent: MockWorkspaceAgent,
		isWorkspaceUnavailable: false,
		gitWatcher: mockGitWatcher,
		hasMoreMessages: false,
		onOpenTarget: fn(),
	},
	render: (args) => <ChatOverviewCard {...args} store={createStore()} />,
};

export default meta;
type Story = StoryObj<typeof ChatOverviewCard>;

export const Default: Story = {};

export const AutomationsLoading: Story = {
	args: {
		chat: MockChat,
		workspace: undefined,
		workspaceAgent: undefined,
		gitWatcher: { repositories: new Map() },
	},
	parameters: {
		features: [],
		experiments: ["chat-automations"],
		queries: [{ key: preferenceSettingsKey, data: MockUserPreferenceSettings }],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getChatAutomationsForChat").mockReturnValue(
			new Promise(() => undefined),
		);
	},
};

export const AutomationsDisabled: Story = {
	...AutomationsLoading,
	parameters: {
		features: [],
		experiments: [],
		queries: [{ key: preferenceSettingsKey, data: MockUserPreferenceSettings }],
	},
};

export const AutomationsRefetching: Story = {
	...AutomationsLoading,
	parameters: {
		features: [],
		experiments: ["chat-automations"],
		queries: [
			{ key: preferenceSettingsKey, data: MockUserPreferenceSettings },
			{
				key: chatAutomationsForChatKey(MockChat.organization_id, MockChat.id),
				data: [
					{ ...MockChatAutomation, organization_id: MockChat.organization_id },
				],
			},
		],
	},
	decorators: [
		(Story) => {
			const queryClient = useQueryClient();
			useEffect(() => {
				void queryClient.invalidateQueries({
					queryKey: chatAutomationsForChatKey(
						MockChat.organization_id,
						MockChat.id,
					),
					exact: true,
				});
			}, [queryClient]);
			return <Story />;
		},
	],
};

/** During a socket reconnect the card hides the cached diff and its link. */
export const RepositoriesReconnecting: Story = {
	args: {
		gitWatcher: { ...mockGitWatcher, staleRepoRoots: ["/home/coder/coder"] },
	},
};

/** The user's saved order puts Branches above Repositories. */
export const SavedSectionOrder: Story = {
	parameters: {
		queries: [
			{ key: chatCostTreeKey(MockChat.id), data: mockCost },
			{
				key: preferenceSettingsKey,
				data: {
					...MockUserPreferenceSettings,
					chat_overview_section_order: ["pull_requests", "repositories"],
				},
			},
		],
	},
};

/** The earlier attachments failed to load: Attachments shows the error and a retry. */
export const EarlierAttachmentsError: Story = {
	args: { hasMoreMessages: true },
	beforeEach: () => {
		spyOn(API.experimental, "getChatAttachments").mockRejectedValue(
			mockApiError({ message: "Failed to get chat attachments." }),
		);
	},
};

/**
 * The chat's record lists the files it still stores. Attachments shows those,
 * by who added them, and says that the chat's limit removed an older one.
 */
export const StoredAttachments: Story = {
	args: {
		chat: {
			...MockChat,
			diff_statuses: [MockChatDiffStatus],
			files: [
				{ ...MockChatFileMetadata, id: "upload-file" },
				{ ...MockChatFileMetadata, id: "report-file" },
			],
		},
	},
	render: (args) => (
		<ChatOverviewCard
			{...args}
			store={createStore([
				mockEvictedUploadMessage,
				mockUploadMessage,
				mockAgentReportMessage,
			])}
		/>
	),
};
