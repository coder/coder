import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import type { ChatStatus } from "#/api/typesGenerated";
import { MockChatDiffStatus } from "#/testHelpers/chatEntities";
import { mockApiError } from "#/testHelpers/entities";
import { defaultOverviewSectionOrder } from "../utils/overviewSectionOrder";
import type { MessageAttachment } from "./ChatConversation/messageHelpers";
import type { OverviewWorkspace } from "./ChatOverviewCardHeader";
import {
	type ChatOverview,
	ChatOverviewCardView,
} from "./ChatOverviewCardView";

const mockWorkspace = {
	name: "fix-pr-32175",
	href: "/@owner/fix-pr-32175",
	status: { kind: "stopping_soon", label: "Stops in 58m" },
} satisfies OverviewWorkspace;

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

const mockChatOverview: ChatOverview = {
	cost: { total_cost_micros: 23_960_000, unpriced_request_count: 0 },
	isSubagent: false,
	workspace: mockWorkspace,
	repos: [mockRepo("coder", "ci/queue-only-jobs", 82, 33)],
	pullRequests: [
		{
			number: "4821",
			status: {
				...MockChatDiffStatus,
				pull_request_title: "ci: queue only the jobs a change needs",
				additions: 120,
				deletions: 41,
			},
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
	repos: [],
	pullRequests: [],
	subagents: [],
	attachments: [],
};

const mockLongChatOverview: ChatOverview = {
	...mockChatOverview,
	repos: [
		mockRepo("api", "feat/a-very-long-branch-name-for-the-api-service", 120, 0),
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
		sectionOrder: defaultOverviewSectionOrder,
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

export const ReorderedSections: Story = {
	args: {
		sectionOrder: ["attachments", "subagents", "pull_requests", "repositories"],
	},
};

/**
 * Keyboard focus in a section shows its arrows and its drag handle. The
 * first section cannot move up.
 */
export const SectionReorderControls: Story = {
	play: async ({ canvasElement }) => {
		within(canvasElement).getByRole("button", { name: "Repositories" }).focus();
		await userEvent.tab();
	},
};

/** A section that the keyboard picked up, before it moves. */
export const SectionPickedUp: Story = {
	play: async ({ canvasElement }) => {
		within(canvasElement)
			.getByRole("button", { name: "Reorder Pull requests" })
			.focus();
		await userEvent.keyboard("[Space]");
	},
};

export const CollapsedSections: Story = {
	args: { collapsedSections: ["repositories", "subagents"] },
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

export const CostWithoutWorkspace: Story = {
	args: {
		overview: { ...mockChatOverview, workspace: undefined },
	},
};

export const WorkspaceWithoutCost: Story = {
	args: {
		overview: { ...mockChatOverview, cost: undefined },
	},
};

/** The card's only data is the workspace, so it has no sections. */
export const WorkspaceOnly: Story = {
	args: {
		overview: { ...mockEmptyChatOverview, workspace: mockWorkspace },
	},
};

export const WorkspaceUnavailable: Story = {
	args: {
		overview: { ...mockChatOverview, workspace: "unavailable" },
	},
};

export const WorkspaceIssue: Story = {
	args: {
		overview: {
			...mockChatOverview,
			workspace: {
				...mockWorkspace,
				status: { kind: "issue", label: "Startup failed" },
			},
		},
	},
};

export const WorkspaceInProgress: Story = {
	args: {
		overview: {
			...mockChatOverview,
			workspace: {
				...mockWorkspace,
				status: { kind: "in_progress", label: "Starting" },
			},
		},
	},
};

export const WorkspaceRunning: Story = {
	args: {
		overview: {
			...mockChatOverview,
			workspace: {
				...mockWorkspace,
				status: { kind: "running", label: "Running" },
			},
		},
	},
};

export const WorkspaceStopped: Story = {
	args: {
		overview: {
			...mockChatOverview,
			workspace: {
				...mockWorkspace,
				status: { kind: "stopped", label: "Stopped" },
			},
		},
	},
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
		// The row with the truncated branch follows the Repositories heading
		// and its reorder controls.
		within(canvasElement)
			.getByRole("button", { name: "Reorder Repositories" })
			.focus();
		await userEvent.tab();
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
				name: "Show all 5 repositories",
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
 * A large chat lists 5 of its 7 non-idle subagents, the ones that need the user
 * first, and counts all 112.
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

/** Every subagent is idle: the section keeps only its count. */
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
