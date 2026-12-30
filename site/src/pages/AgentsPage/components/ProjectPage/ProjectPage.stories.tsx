import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, within } from "storybook/test";
import { chatProjectSkillsKey } from "#/api/queries/chatProjectSkills";
import {
	chatProjectACLKey,
	chatProjectInstructionsKey,
} from "#/api/queries/chatProjects";
import { chatCostTreeKey, projectChatsKey } from "#/api/queries/chats";
import type { Chat, ChatProject, ChatProjectACL } from "#/api/typesGenerated";
import { MockChat, mockChatCost } from "#/testHelpers/chatEntities";
import {
	MockChatProject,
	MockChatProjectACL,
	MockChatProjectInstructions,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import { MockSkills } from "#/testHelpers/skills";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { ProjectPage } from "./ProjectPage";

const chatQueries = (chats: Chat[]) => [
	{
		key: projectChatsKey(MockChatProject.id),
		data: {
			pages: [
				chats.map((chat) => ({ ...chat, project_id: MockChatProject.id })),
			],
			pageParams: [0],
		},
	},
	...chats.map((chat) => ({
		key: chatCostTreeKey(chat.id),
		data: mockChatCost(chat.id, 1_234_000),
	})),
];

const mockACL: ChatProjectACL = { ...MockChatProjectACL, groups: [] };

const mockProjectWithoutDescription: ChatProject = {
	...MockChatProject,
	description: "",
};

const mockProjectWithLongNameAndDescription: ChatProject = {
	...MockChatProject,
	name: "N".repeat(64),
	description: "d".repeat(1024),
};

const meta: Meta<typeof ProjectPage> = {
	title: "pages/AgentsPage/ProjectPage/ProjectPage",
	component: ProjectPage,
	decorators: [
		(Story) => (
			<div className="flex h-screen flex-col">
				<Story />
			</div>
		),
		withAuthProvider,
		withDashboardProvider,
	],
	args: {
		project: MockChatProject,
		children: (
			<div className="flex h-32 items-center justify-center rounded-lg border border-dashed text-sm text-content-secondary">
				Composer
			</div>
		),
		onNewChat: fn(),
	},
	parameters: {
		user: MockUserOwner,
		features: ["aibridge"],
		queries: [
			...chatQueries([
				{ ...MockChat, id: "chat-1", title: "Plan the launch" },
				{
					...MockChat,
					id: "chat-2",
					title: "Draft the announcement",
					status: "running",
				},
			]),
			{
				key: chatProjectInstructionsKey(MockChatProject.id),
				data: MockChatProjectInstructions,
			},
			{
				key: chatProjectSkillsKey(MockChatProject.id),
				data: MockSkills,
			},
			{ key: chatProjectACLKey(MockChatProject.id), data: mockACL },
		],
	},
};

export default meta;
type Story = StoryObj<typeof ProjectPage>;

export const Desktop: Story = {};

export const WithoutDescription: Story = {
	parameters: {
		pixel: { matrix: { viewports: ["phone", "desktop"] } },
	},
	args: { project: mockProjectWithoutDescription },
};

export const LongNameAndDescription: Story = {
	parameters: {
		pixel: { matrix: { viewports: ["phone", "desktop"] } },
	},
	args: { project: mockProjectWithLongNameAndDescription },
};

/**
 * Enough chats to overflow a phone screen, scrolled to the last one, so the
 * screenshot shows the header staying in place above the scrolled content.
 */
export const Mobile: Story = {
	parameters: {
		viewport: { defaultViewport: "iphone12" },
		pixel: { matrix: { viewports: ["phone"] } },
		queries: [
			...chatQueries(
				Array.from({ length: 12 }, (_, index) => ({
					...MockChat,
					id: `chat-${index}`,
					title: `Chat ${index + 1}`,
				})),
			),
			{
				key: chatProjectInstructionsKey(MockChatProject.id),
				data: MockChatProjectInstructions,
			},
			{
				key: chatProjectSkillsKey(MockChatProject.id),
				data: MockSkills,
			},
			{ key: chatProjectACLKey(MockChatProject.id), data: mockACL },
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const lastChat = await canvas.findByText("Chat 12");
		lastChat.scrollIntoView({ block: "end", behavior: "instant" });
	},
};

export const MobileProjectPage320x640: Story = {
	...Mobile,
	decorators: [
		(Story) => (
			<div className="h-[640px] w-[320px]">
				<Story />
			</div>
		),
	],
};

export const MobileProjectPage320x256: Story = {
	...Mobile,
	decorators: [
		(Story) => (
			<div className="h-[256px] w-[320px]">
				<Story />
			</div>
		),
	],
	play: async ({ canvasElement }) => {
		await within(canvasElement).findByText("Chat 12");
	},
};

/** Another user's project in a multi-organization deployment. */
export const OwnedByAnotherUser: Story = {
	args: { project: { ...MockChatProject, owner_id: MockUserMember.id } },
	parameters: {
		showOrganizations: true,
		queries: [
			...chatQueries([{ ...MockChat, id: "chat-1", title: "Plan the launch" }]),
			{
				key: chatProjectInstructionsKey(MockChatProject.id),
				data: MockChatProjectInstructions,
			},
			{
				key: chatProjectSkillsKey(MockChatProject.id),
				data: MockSkills,
			},
			{
				key: chatProjectACLKey(MockChatProject.id),
				data: {
					owner: MockUserMember,
					users: [{ ...MockUserOwner, role: "admin" }],
					groups: [],
				},
			},
		],
	},
};

export const WithoutUpdateOrDeletePermission: Story = {
	args: {
		project: {
			...MockChatProject,
			permissions: { update: false, delete: false, share: false },
		},
	},
};

export const WithoutDeletePermission: Story = {
	args: {
		project: {
			...MockChatProject,
			permissions: { update: true, delete: false, share: true },
		},
	},
};

/** A chat that moved to another project leaves the list before the refetch. */
export const ChatMovedToAnotherProject: Story = {
	parameters: {
		queries: [
			{
				key: projectChatsKey(MockChatProject.id),
				data: {
					pages: [
						[
							{
								...MockChat,
								id: "chat-1",
								title: "Plan the launch",
								project_id: MockChatProject.id,
							},
							{
								...MockChat,
								id: "chat-2",
								title: "Moved to another project",
								project_id: "billing",
							},
						],
					],
					pageParams: [0],
				},
			},
			{
				key: chatCostTreeKey("chat-1"),
				data: mockChatCost("chat-1", 1_234_000),
			},
			{
				key: chatProjectInstructionsKey(MockChatProject.id),
				data: MockChatProjectInstructions,
			},
			{
				key: chatProjectSkillsKey(MockChatProject.id),
				data: MockSkills,
			},
			{ key: chatProjectACLKey(MockChatProject.id), data: mockACL },
		],
	},
};
