import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen, userEvent, within } from "storybook/test";
import { chatProjectsKey } from "#/api/queries/chatProjects";
import { chatCostTreeKey } from "#/api/queries/chats";
import type { Chat } from "#/api/typesGenerated";
import { MockChat, mockChatCost } from "#/testHelpers/chatEntities";
import {
	MockChatProject,
	MockUserMember,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import { withDashboardProvider } from "#/testHelpers/storybook";
import { ProjectChatsListView } from "./ProjectChatsListView";

const chats: Chat[] = [
	{
		...MockChat,
		id: "chat-running",
		title: "Add retries to the deploy script",
		status: "running",
		diff_status: {
			chat_id: "chat-running",
			head_branch: "feature/deploy-retries",
			url: "https://github.com/coder/coder/pull/1",
			pull_request_state: "open",
			pull_request_title: "Add retries to the deploy script",
			pull_request_draft: false,
			changes_requested: false,
			additions: 42,
			deletions: 7,
			changed_files: 3,
		},
	},
	{
		...MockChat,
		id: "chat-merged",
		title: "Fix the flaky login test",
		diff_status: {
			chat_id: "chat-merged",
			url: "https://github.com/coder/coder/pull/2",
			pull_request_state: "merged",
			pull_request_title: "Fix the flaky login test",
			pull_request_draft: false,
			changes_requested: false,
			additions: 3,
			deletions: 12,
			changed_files: 1,
		},
	},
	{
		...MockChat,
		id: "chat-other-owner",
		title: "Investigate the slow dashboard query",
		status: "error",
		owner_id: MockUserMember.id,
		owner_username: MockUserMember.username,
		owner_name: MockUserMember.name,
	},
	{
		...MockChat,
		id: "chat-long-title",
		title: "T".repeat(200),
	},
];

const meta: Meta<typeof ProjectChatsListView> = {
	title: "pages/AgentsPage/ProjectPage/ProjectChatsListView",
	component: ProjectChatsListView,
	decorators: [
		(Story) => (
			<div className="max-w-5xl p-6">
				<Story />
			</div>
		),
		withDashboardProvider,
	],
	args: {
		chats,
		error: undefined,
		onRetry: fn(),
		hasNextPage: false,
		isFetchingNextPage: false,
		onLoadMore: fn(),
		currentUser: MockUserOwner,
		actions: {
			clearChatErrorReason: fn(),
			navigateAfterArchive: fn(),
			onOpenRenameDialog: fn(),
		},
		showCost: true,
	},
	parameters: {
		queries: [
			...chats.map((chat, index) => ({
				key: chatCostTreeKey(chat.id),
				data: mockChatCost(chat.id, [1_234_000, 5_000, 0, 87_650_000][index]),
			})),
			{ key: chatProjectsKey, data: [MockChatProject] },
		],
	},
};

export default meta;
type Story = StoryObj<typeof ProjectChatsListView>;

export const Populated: Story = {};

/**
 * Watch events give a cached row a newer activity time without moving it,
 * so the last cached chat here has the newest activity and leads the list.
 */
export const SortedByRecentActivity: Story = {
	args: {
		chats: [
			...chats.slice(0, 3),
			{ ...chats[3], updated_at: "2024-01-01T00:10:00Z" },
		],
	},
};

const mockPinnedRunningChat: Chat = { ...chats[0], pin_order: 2 };
const mockPinnedMergedChat: Chat = { ...chats[1], pin_order: 1 };
const mockOtherOwnerPinnedChat: Chat = { ...chats[2], pin_order: 1 };

/**
 * The viewer's pins lead the page in pin order. Another owner's pin is their
 * own sidebar preference, so that chat stays under Chats.
 */
export const WithPinnedChats: Story = {
	args: {
		chats: [
			mockPinnedRunningChat,
			mockPinnedMergedChat,
			mockOtherOwnerPinnedChat,
			chats[3],
		],
	},
};

export const OnlyPinnedChats: Story = {
	args: { chats: [mockPinnedRunningChat, mockPinnedMergedChat] },
};

export const OnlyPinnedChatsMoreToLoad: Story = {
	args: {
		...OnlyPinnedChats.args,
		hasNextPage: true,
		isFetchingNextPage: true,
	},
};

export const OnlyPinnedChatsLoadError: Story = {
	args: {
		...OnlyPinnedChats.args,
		hasNextPage: true,
		error: mockApiError({ message: "Failed to load chats." }),
	},
};

export const MoreToLoad: Story = {
	args: { hasNextPage: true, isFetchingNextPage: true },
};

export const RowActionsOpen: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("button", {
				name: `Open chat actions for ${chats[0].title}`,
			}),
		);
	},
};

export const RowContextMenuOpen: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const link = canvas.getByRole("link", {
			name: new RegExp(chats[0].title),
		});
		const { left, top, height } = link.getBoundingClientRect();
		// Without coordinates the menu opens at the viewport's corner.
		await userEvent.pointer({
			target: link,
			keys: "[MouseRight]",
			coords: { clientX: left + 160, clientY: top + height / 2 },
		});
	},
};

export const CopySubmenuOpen: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: `Open chat actions for ${chats[0].title}`,
			}),
		);
		await userEvent.click(
			within(canvasElement.ownerDocument.body).getByRole("menuitem", {
				name: "Copy",
			}),
		);
	},
};

export const OtherOwnerActionsOpen: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: `Open chat actions for ${chats[2].title}`,
			}),
		);
	},
};

export const WithoutActions: Story = {
	args: { actions: undefined },
};

export const WithoutCost: Story = {
	args: { showCost: false },
};

export const PartialCost: Story = {
	parameters: {
		queries: [
			...chats.map((chat, index) => ({
				key: chatCostTreeKey(chat.id),
				data: {
					...mockChatCost(chat.id, [1_234_000, 5_000, 0, 87_650_000][index]),
					unpriced_request_count: index === 0 ? 2 : 0,
				},
			})),
			{ key: chatProjectsKey, data: [MockChatProject] },
		],
	},
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			await within(canvasElement).findByRole("button", {
				name: "Cost incomplete",
			}),
		);
		await screen.findByRole("dialog");
	},
};

export const Loading: Story = {
	args: { chats: undefined },
};

export const LoadError: Story = {
	args: {
		chats: undefined,
		error: mockApiError({ message: "Failed to load chats." }),
	},
};

export const Empty: Story = {
	args: { chats: [] },
};
