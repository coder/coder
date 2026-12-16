import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import type { ChatStatus } from "#/api/typesGenerated";
import { MockChatDiffStatus } from "#/testHelpers/chatEntities";
import { mockApiError } from "#/testHelpers/entities";
import { overviewSectionIds } from "../utils/overviewSections";
import type { MessageAttachment } from "./ChatConversation/messageHelpers";
import type { OverviewWorkspace } from "./ChatOverviewCardSummary";
import {
	type ChatOverview,
	ChatOverviewCardView,
} from "./ChatOverviewCardView";

const mockAttachment = (
	name: string,
	mediaType: string,
): MessageAttachment => ({
	key: name,
	role: "assistant",
	file: { type: "file", media_type: mediaType, name, file_id: name },
	href: `/api/experimental/chats/files/${name}`,
});

const mockRepo = (
	name: string,
	branch: string,
	additions: number,
	deletions: number,
): ChatOverview["repos"][number] => ({
	root: `/home/coder/${name}`,
	name,
	branch,
	additions,
	deletions,
});

const mockDetachedRepo = mockRepo("provisioner", "", 1, 1);

const mockOverviewWorkspace = {
	name: "fix-pr-32175",
	href: "/@admin/fix-pr-32175",
	status: { kind: "running", label: "Running" },
} satisfies OverviewWorkspace;

const mockChatOverview: ChatOverview = {
	cost: { total_cost_micros: 23_960_000, unpriced_request_count: 0 },
	isSubagent: false,
	workspace: mockOverviewWorkspace,
	repos: [mockRepo("coder", "ci/queue-only-jobs", 82, 33)],
	pullRequests: [
		{
			number: "4821",
			status: {
				...MockChatDiffStatus,
				pr_number: 4821,
				url: "https://github.com/coder/coder/pull/4821",
				pull_request_title: "ci: queue only the jobs a change needs",
				additions: 120,
				deletions: 41,
			},
			isSelectable: true,
		},
	],
	subagents: [
		{ id: "sub-1", title: "Find the flaky queue test", status: "running" },
		{ id: "sub-2", title: "Measure CI cost per job", status: "waiting" },
	],
	attachments: [
		mockAttachment("ci-cost-plan.html", "text/html"),
		mockAttachment("flaky-test-report.md", "text/markdown"),
		mockAttachment("queue-1440.png", "image/png"),
		mockAttachment("queue-1280.png", "image/png"),
	],
};

const mockEmptyChatOverview: ChatOverview = {
	cost: undefined,
	isSubagent: false,
	workspace: undefined,
	repos: [],
	pullRequests: [],
	subagents: [],
	attachments: [],
};

const mockLongChatOverview: ChatOverview = {
	...mockChatOverview,
	repos: [
		mockRepo("api", "feat/a-very-long-branch-name-for-api", 120, 0),
		mockRepo("site", "feat/a-very-long-branch-name-for-site", 240, 9),
		mockDetachedRepo,
		mockRepo("docs", "docs/overview-card", 36, 18),
		mockRepo("agent", "fix/agent-git-watcher", 4, 2),
	],
};

const meta: Meta<typeof ChatOverviewCardView> = {
	title: "pages/AgentsPage/ChatOverviewCardView",
	component: ChatOverviewCardView,
	args: {
		overview: mockChatOverview,
		sectionOrder: overviewSectionIds,
		onReorderSections: fn(),
		collapsedSections: [],
		onToggleSection: fn(),
		onOpenTarget: fn(),
	},
	decorators: [
		(Story) => (
			<div className="p-4">
				<Story />
			</div>
		),
	],
};

export default meta;
type Story = StoryObj<typeof ChatOverviewCardView>;

export const Full: Story = {};

export const PullRequestMenu: Story = {
	play: async ({ canvasElement }) => {
		const target = within(canvasElement).getByRole("button", { name: /#4821/ });
		const { x, y, width, height } = target.getBoundingClientRect();
		await userEvent.pointer({
			keys: "[MouseRight]",
			target,
			coords: { clientX: x + width / 2, clientY: y + height / 2 },
		});
	},
};

export const CollapsedSections: Story = {
	args: { collapsedSections: overviewSectionIds },
};

/** Collapsed sections sit beside open ones, here with a row toggle. */
export const SomeSectionsCollapsed: Story = {
	args: {
		overview: mockLongChatOverview,
		collapsedSections: ["pull_requests", "attachments"],
	},
};

/** The user's order puts Attachments first. */
export const ReorderedSections: Story = {
	args: {
		sectionOrder: ["attachments", "subagents", "pull_requests", "repositories"],
	},
};

/**
 * A click on a section's handle opens its move menu. The handle is hidden
 * until hovering or keyboard focus inside the section shows it.
 */
export const SectionMoveMenu: Story = {
	play: async ({ canvasElement }) => {
		// The first section, so the capture has a menu item that cannot move it.
		const canvas = within(canvasElement);
		canvas.getByRole("button", { name: "Repositories" }).focus();
		await userEvent.click(
			canvas.getByRole("button", { name: "Reorder Repositories" }),
		);
	},
};

/** A press on the handle while its menu is open closes the menu. */
export const SectionMoveMenuClosedByHandle: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		canvas.getByRole("button", { name: "Repositories" }).focus();
		const handle = canvas.getByRole("button", { name: "Reorder Repositories" });
		await userEvent.click(handle);
		await userEvent.click(handle);
	},
};

/** Until the saved order loads, a section has no reorder controls to show. */
export const SectionWithoutSavedOrder: Story = {
	args: { onReorderSections: undefined },
	play: async ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("button", { name: "Pull requests" })
			.focus();
	},
};

/** A section picked up with the keyboard fades and keeps its handle shown. */
export const SectionDragged: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		canvas.getByRole("button", { name: "Pull requests" }).focus();
		canvas.getByRole("button", { name: "Reorder Pull requests" }).focus();
		await userEvent.keyboard("[Space]");
	},
};

/** Space picks a section up and drops it without opening the move menu. */
export const SectionDroppedWithKeyboard: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		canvas.getByRole("button", { name: "Pull requests" }).focus();
		canvas.getByRole("button", { name: "Reorder Pull requests" }).focus();
		await userEvent.keyboard("[Space]");
		await userEvent.keyboard("[Space]");
	},
};

export const Empty: Story = {
	args: { overview: mockEmptyChatOverview },
};

export const Loading: Story = {
	args: { overview: mockEmptyChatOverview, isLoading: true },
};

export const SubagentCost: Story = {
	args: {
		overview: {
			...mockChatOverview,
			cost: { total_cost_micros: 4_120_000, unpriced_request_count: 2 },
			isSubagent: true,
			subagents: [],
		},
	},
};

export const CostUnavailable: Story = {
	args: {
		overview: { ...mockChatOverview, cost: "unavailable" },
	},
};

/** Without a cost, the workspace takes the top area's full width. */
export const WorkspaceOnly: Story = {
	args: {
		overview: {
			...mockChatOverview,
			cost: undefined,
			workspace: {
				...mockOverviewWorkspace,
				name: "a-workspace-name-too-long-for-one-line",
			},
		},
	},
};

/** A long workspace name still truncates after the cost narrows to its amount. */
export const LongWorkspaceName: Story = {
	args: {
		overview: {
			...mockChatOverview,
			workspace: {
				...mockOverviewWorkspace,
				name: "a-workspace-name-too-long-to-fit-beside-the-cost",
			},
		},
	},
};

/** The workspace name fits by using spare width from the cost. */
export const WorkspaceNameBesideSpareCost: Story = {
	args: {
		overview: {
			...mockChatOverview,
			workspace: {
				...mockOverviewWorkspace,
				name: "my-long-workspace-name",
			},
		},
	},
};

/** The cost grows past its usual width so the full amount stays visible. */
export const WideCost: Story = {
	args: {
		overview: {
			...mockChatOverview,
			cost: { total_cost_micros: 1_234_567_890_000, unpriced_request_count: 0 },
		},
	},
};

/** A wide cost keeps its full amount, so a long workspace name truncates. */
export const WideCostLongWorkspaceName: Story = {
	args: {
		overview: {
			...mockChatOverview,
			cost: { total_cost_micros: 1_234_567_890_000, unpriced_request_count: 0 },
			workspace: {
				...mockOverviewWorkspace,
				name: "a-workspace-name-too-long-to-fit-beside-the-cost",
			},
		},
	},
};

/** Without a workspace, the cost takes the top area's full width. */
export const CostOnly: Story = {
	args: { overview: { ...mockChatOverview, workspace: undefined } },
};

const mockWorkspaceStatuses: OverviewWorkspace[] = [
	{
		...mockOverviewWorkspace,
		status: { kind: "issue", label: "Startup failed" },
	},
	{
		...mockOverviewWorkspace,
		status: { kind: "stopping_soon", label: "Stops in 58m" },
	},
	{
		...mockOverviewWorkspace,
		status: { kind: "in_progress", label: "Starting" },
	},
	mockOverviewWorkspace,
	{ ...mockOverviewWorkspace, status: { kind: "stopped", label: "Stopped" } },
	"unavailable",
];

/** One card per workspace status group, then a workspace that failed to load. */
export const WorkspaceStatuses: Story = {
	render: (args) => (
		<div className="flex flex-col gap-4">
			{mockWorkspaceStatuses.map((workspace) => (
				<ChatOverviewCardView
					key={workspace === "unavailable" ? workspace : workspace.status.kind}
					{...args}
					overview={{
						...mockEmptyChatOverview,
						cost: args.overview.cost,
						workspace,
					}}
				/>
			))}
		</div>
	),
};

export const EarlierAttachmentsError: Story = {
	args: {
		earlierAttachmentsRequest: {
			error: mockApiError({ message: "Failed to get chat attachments." }),
			isRetrying: false,
			retry: fn(),
		},
	},
};

export const NoCostCleanRepo: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			repos: [mockRepo("coder", "main", 0, 0)],
		},
	},
};

export const TruncatedRowTooltip: Story = {
	args: { overview: mockLongChatOverview },
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("button", {
				name: /^api/,
			}),
		);
	},
};

export const TruncatedRowKeyboardFocus: Story = {
	args: { overview: mockLongChatOverview },
	play: async ({ canvasElement }) => {
		within(canvasElement).getByRole("button", { name: /^api/ }).focus();
	},
};

export const ManyRows: Story = {
	args: { overview: mockLongChatOverview },
};

export const ManyRowsExpanded: Story = {
	args: { overview: mockLongChatOverview },
	play: async ({ canvasElement }) => {
		const repositories = within(canvasElement).getByRole("region", {
			name: "Repositories",
		});
		await userEvent.click(
			within(repositories).getByRole("button", {
				name: "Show 2 more repositories",
			}),
		);
	},
};

const mockBusyStatuses: Partial<Record<number, ChatStatus>> = {
	0: "running",
	16: "running",
	32: "error",
	48: "running",
	64: "requires_action",
	80: "running",
	96: "interrupting",
};

/**
 * A large chat lists 5 of its 112 subagents, the ones that need the user
 * first, and counts all of them.
 */
export const ManySubagents: Story = {
	args: {
		overview: {
			...mockChatOverview,
			subagents: Array.from({ length: 112 }, (_, index) => ({
				id: `sub-${index}`,
				title: `Subagent ${index + 1}`,
				status: mockBusyStatuses[index] ?? "waiting",
			})),
		},
	},
};

/** Every subagent is idle: the section still lists them under its count. */
export const IdleSubagents: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			subagents: mockChatOverview.subagents.map((subagent) => ({
				...subagent,
				status: "waiting",
			})),
		},
	},
};
