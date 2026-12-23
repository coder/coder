import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen, spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import type { ChatDiffStatus, ChatStatus } from "#/api/typesGenerated";
import { MockChatDiffStatus } from "#/testHelpers/chatEntities";
import { mockApiError, mockAxiosError } from "#/testHelpers/entities";
import type {
	OverviewAttachment,
	OverviewAttachmentSource,
} from "../utils/overviewAttachments";
import { overviewSectionIds } from "../utils/overviewSections";
import type { OverviewWorkspace } from "./ChatOverviewCardSummary";
import {
	type ChatOverview,
	ChatOverviewCardView,
} from "./ChatOverviewCardView";

const mockAttachment = (
	name: string,
	mediaType: string,
	source: OverviewAttachmentSource = "agent",
): OverviewAttachment => ({
	key: name,
	role: source === "agent" ? "assistant" : "user",
	source,
	authorName: source === "team" ? "Alex" : undefined,
	file: { type: "file", media_type: mediaType, name, file_id: name },
	href: `/api/experimental/chats/files/${name}`,
});

/** A picture that loads without a server, in one flat color. */
const mockImage = (
	name: string,
	color: string,
	source?: OverviewAttachmentSource,
): OverviewAttachment => ({
	...mockAttachment(name, "image/png", source),
	href: `data:image/svg+xml,${encodeURIComponent(
		`<svg xmlns="http://www.w3.org/2000/svg" width="320" height="200"><rect width="320" height="200" fill="${color}"/></svg>`,
	)}`,
});

/**
 * Two attachments from each source. Alex owns the chat, so the viewer is
 * someone else who also posted to it.
 */
const mockMixedAttachments: OverviewAttachment[] = [
	mockImage("migration-error.png", "#ef4444", "you"),
	mockImage("schema-before.png", "#3b82f6", "team"),
	mockImage("schema-after.png", "#10b981", "agent"),
	mockAttachment("migration-notes.md", "text/markdown", "you"),
	mockAttachment("rollback-plan.pdf", "application/pdf", "team"),
	mockAttachment("migration-report.html", "text/html", "agent"),
];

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
	automations: [
		{
			kind: "schedule",
			organization_id: "org",
			id: "daily",
			name: "Daily build report",
			enabled: true,
			createdChat: false,
		},
		{
			kind: "schedule",
			organization_id: "org",
			id: "weekly",
			name: "Weekly dependency review and security updates",
			enabled: false,
			createdChat: false,
		},
		{
			kind: "mcp_event",
			organization_id: "org",
			id: "start",
			name: "Issue triage",
			enabled: true,
			createdChat: true,
		},
	],
	cost: { total_cost_micros: 23_960_000, unpriced_request_count: 0 },
	isSubagent: false,
	workspace: mockOverviewWorkspace,
	repos: [mockRepo("coder", "ci/queue-only-jobs", 82, 33)],
	branches: [
		{
			...MockChatDiffStatus,
			pull_request_title: "ci: queue only the jobs a change needs",
			additions: 168,
			deletions: 42,
		},
	],
	subagents: [
		{ id: "sub-1", title: "Find the flaky queue test", status: "running" },
		{ id: "sub-2", title: "Measure CI cost per job", status: "waiting" },
	],
	attachments: [
		mockAttachment("ci-cost-plan.html", "text/html"),
		mockAttachment("flaky-test-report.md", "text/markdown"),
		mockImage("queue-1440.png", "#3b82f6"),
		mockImage("queue-1280.png", "#10b981"),
	],
	hasEvictedAttachments: false,
};

const mockEmptyChatOverview: ChatOverview = {
	cost: undefined,
	isSubagent: false,
	workspace: undefined,
	repos: [],
	branches: [],
	subagents: [],
	attachments: [],
	hasEvictedAttachments: false,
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
		const target = within(canvasElement).getByRole("button", { name: /#123/ });
		const { x, y, width, height } = target.getBoundingClientRect();
		await userEvent.pointer({
			keys: "[MouseRight]",
			target,
			coords: { clientX: x + width / 2, clientY: y + height / 2 },
		});
	},
};

const mockBranch = {
	...MockChatDiffStatus,
	git_branch: "docs/migration",
	url: "https://github.example.com/coder/coder/tree/docs/migration",
	pr_number: undefined,
	pull_request_state: undefined,
	pull_request_title: "",
};

const mockMultiRepoOverview: ChatOverview = {
	...mockEmptyChatOverview,
	branches: [
		{
			...MockChatDiffStatus,
			git_branch: "fix/timing",
			pr_number: 120,
			url: "https://github.example.com/coder/coder/pull/120",
			pull_request_state: "merged",
		},
		mockBranch,
		{
			...MockChatDiffStatus,
			git_branch: "ci/cache",
			pr_number: 121,
			url: "https://github.example.com/coder/coder/pull/121",
			pull_request_title: "ci: cache Go modules",
			pull_request_draft: true,
			additions: 0,
			deletions: 16,
		},
		{
			...MockChatDiffStatus,
			remote_origin: "git@github.example.com:coder/docs.git",
			url: "https://github.example.com/coder/docs/pull/123",
			pull_request_title: "docs: update migration guide",
			changes_requested: true,
			additions: 124,
			deletions: 38,
		},
		{ ...MockChatDiffStatus, approved: true, additions: 52, deletions: 7 },
	],
};

const mockCurrentDraft: ChatDiffStatus = {
	...MockChatDiffStatus,
	pull_request_draft: true,
	pull_request_title: "Update the cache key",
};

/** The chat returned to an older draft after tracking newer branches. */
export const OpenPullRequestsFirst: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			primaryBranch: mockCurrentDraft,
			branches: [
				mockCurrentDraft,
				{
					...MockChatDiffStatus,
					git_branch: "fix/queue",
					pr_number: 124,
					url: "https://github.example.com/coder/coder/pull/124",
					pull_request_title: "Fix queue timing",
					approved: true,
				},
				{
					...MockChatDiffStatus,
					git_branch: "fix/retry",
					pr_number: 125,
					url: "https://github.example.com/coder/coder/pull/125",
					pull_request_title: "Retry failed jobs",
					changes_requested: true,
				},
				{
					...MockChatDiffStatus,
					git_branch: "fix/logs",
					pr_number: 126,
					url: "https://github.example.com/coder/coder/pull/126",
					pull_request_title: "Log the job ID",
				},
				{
					...MockChatDiffStatus,
					git_branch: "fix/build",
					pr_number: 127,
					url: "https://github.example.com/coder/coder/pull/127",
					pull_request_title: "Fix the build",
					pull_request_state: "merged",
				},
			],
		},
	},
};

/** Expanding reveals the in-review and merged rows below the three-row preview. */
export const OpenPullRequestsFirstExpanded: Story = {
	...OpenPullRequestsFirst,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "Show 2 more branches",
			}),
		);
	},
};

export const MultipleRepos: Story = {
	args: { overview: mockMultiRepoOverview },
};

export const SameRepoPathOnDifferentHosts: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			branches: [
				MockChatDiffStatus,
				{
					...MockChatDiffStatus,
					remote_origin: "git@github.example.com:coder/coder.git",
					url: "https://github.example.com/coder/coder/pull/123",
				},
			],
		},
	},
};

export const MultipleReposExpanded: Story = {
	args: { overview: mockMultiRepoOverview },
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "Show 2 more branches",
			}),
		);
	},
};

export const OnlyOneRepoWithPRs: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			branches: [
				{
					...mockBranch,
					remote_origin: "https://github.example.com/coder/docs",
				},
				{ ...MockChatDiffStatus, pull_request_draft: true },
			],
		},
	},
};

export const UnknownPRStatus: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			branches: [{ ...MockChatDiffStatus, pull_request_state: undefined }],
		},
	},
};

export const BranchesWithoutOpenPRs: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			branches: [
				{ ...mockBranch, git_branch: undefined, url: undefined },
				mockBranch,
				{ ...MockChatDiffStatus, pull_request_state: "closed" },
			],
		},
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
		sectionOrder: [
			"attachments",
			"subagents",
			"pull_requests",
			"repositories",
			"automations",
		],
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
		canvas.getByRole("button", { name: "Automations" }).focus();
		await userEvent.click(
			canvas.getByRole("button", { name: "Reorder Automations" }),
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
		within(canvasElement).getByRole("button", { name: "1 branch" }).focus();
	},
};

/** A section picked up with the keyboard fades and keeps its handle shown. */
export const SectionDragged: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		canvas.getByRole("button", { name: "1 branch" }).focus();
		canvas.getByRole("button", { name: "Reorder Branches" }).focus();
		await userEvent.keyboard("[Space]");
	},
};

/** Space picks a section up and drops it without opening the move menu. */
export const SectionDroppedWithKeyboard: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		canvas.getByRole("button", { name: "1 branch" }).focus();
		canvas.getByRole("button", { name: "Reorder Branches" }).focus();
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

export const AutomationsUnavailable: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			automations: { status: "unavailable", isRetrying: false, retry: fn() },
		},
	},
};

export const AutomationsRetrying: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			automations: { status: "unavailable", isRetrying: true, retry: fn() },
		},
	},
};

export const ManyAutomations: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			automations: Array.from({ length: 5 }, (_, index) => ({
				kind: "schedule",
				organization_id: "org",
				id: `automation-${index}`,
				name: `Build report ${index + 1}`,
				enabled: true,
				createdChat: false,
			})),
		},
	},
};

export const ExpandedAutomations: Story = {
	...ManyAutomations,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "Show 2 more automations",
			}),
		);
	},
};

export const PausedAutomationHovered: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			within(canvasElement).getByRole("link", {
				name: /Weekly dependency review/,
			}),
		);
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
			isLoading: false,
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
 * A large chat lists 5 of its 112 subagents, active ones first, and counts all of them.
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

/** An error counts toward the total but prevents an all-idle heading. */
export const SubagentHistory: Story = {
	args: {
		overview: {
			...mockEmptyChatOverview,
			subagents: [
				{ id: "sub-1", title: "Check the new build", status: "waiting" },
				{ id: "sub-2", title: "Run the failing test", status: "error" },
			],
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

const getAttachmentsSection = (canvasElement: HTMLElement) =>
	within(canvasElement).getByRole("region", { name: /attachments?$/i });

/**
 * Attachments from more than one source say who added them, and the heading
 * gets a filter.
 */
export const MixedAttachmentSources: Story = {
	args: {
		overview: { ...mockChatOverview, attachments: mockMixedAttachments },
	},
};

export const AttachmentSourceFilterOpen: Story = {
	...MixedAttachmentSources,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(getAttachmentsSection(canvasElement)).getByRole("button", {
				name: "Filter attachments: All",
			}),
		);
	},
};

/** A collapsed section has no filter. */
export const MixedAttachmentSourcesCollapsed: Story = {
	args: {
		...MixedAttachmentSources.args,
		collapsedSections: ["attachments"],
	},
};

/** The heading still counts every attachment. */
export const AttachmentsFilteredBySource: Story = {
	...MixedAttachmentSources,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(getAttachmentsSection(canvasElement)).getByRole("button", {
				name: "Filter attachments: All",
			}),
		);
		await userEvent.click(screen.getByRole("menuitemradio", { name: /^Team/ }));
	},
};

/** The chat's attachment limit removed its earlier files. */
export const EvictedAttachments: Story = {
	args: {
		overview: { ...mockChatOverview, hasEvictedAttachments: true },
	},
};

/** The heading has no count until the earlier attachments load. */
export const EarlierAttachmentsLoading: Story = {
	args: {
		isLoading: true,
		earlierAttachmentsRequest: {
			isLoading: true,
			error: null,
			isRetrying: false,
			retry: fn(),
		},
	},
};

/**
 * The filter shows no counts while the earlier attachments load, because its
 * sources may gain more.
 */
export const AttachmentSourceFilterWhileLoading: Story = {
	args: {
		...MixedAttachmentSources.args,
		...EarlierAttachmentsLoading.args,
	},
	play: AttachmentSourceFilterOpen.play,
};

const mockManyAttachments: OverviewAttachment[] = [
	...[
		"#3b82f6",
		"#10b981",
		"#f59e0b",
		"#ef4444",
		"#8b5cf6",
		"#14b8a6",
		"#3b82f6",
		"#10b981",
	].map((color, index) => mockImage(`screenshot-${index + 1}.png`, color)),
	...["plan.md", "report.html", "trace.json", "metrics.csv", "notes.txt"].map(
		(name) => mockAttachment(name, "application/octet-stream"),
	),
];

/** Two rows of images and three files, with one toggle for the rest. */
export const ManyAttachments: Story = {
	args: {
		overview: { ...mockChatOverview, attachments: mockManyAttachments },
	},
};

export const ManyAttachmentsExpanded: Story = {
	...ManyAttachments,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(getAttachmentsSection(canvasElement)).getByRole("button", {
				name: "Show 4 more attachments",
			}),
		);
	},
};

/** Focus reveals the teammate's name behind the Team badge. */
export const AttachmentThumbnailFocused: Story = {
	...MixedAttachmentSources,
	play: async ({ canvasElement }) => {
		within(getAttachmentsSection(canvasElement))
			.getByRole("button", { name: "View schema-before.png, Team" })
			.focus();
	},
};

/** The file name and download still fit beside a long owner name. */
export const AttachmentRowFocused: Story = {
	args: {
		overview: {
			...mockChatOverview,
			attachments: [
				{
					...mockAttachment("migration-notes.md", "text/markdown", "team"),
					authorName: "Alexandra Montgomery-Wellington",
				},
				mockAttachment("migration-report.html", "text/html"),
			],
		},
	},
	play: async ({ canvasElement }) => {
		within(getAttachmentsSection(canvasElement))
			.getByRole("button", { name: "migration-notes.md" })
			.focus();
	},
};

/** An image that does not load is listed with the files. */
export const AttachmentImageFailed: Story = {
	args: {
		overview: {
			...mockChatOverview,
			attachments: [
				{
					...mockAttachment("broken.png", "image/png"),
					href: "data:image/png;base64,AAAA",
				},
				...mockChatOverview.attachments,
			],
		},
	},
};

export const AttachmentLightboxOpen: Story = {
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(getAttachmentsSection(canvasElement)).getByRole("button", {
				name: "View queue-1440.png",
			}),
		);
	},
};

const viewFlakyTestReport = async ({
	canvasElement,
}: {
	canvasElement: HTMLElement;
}) => {
	await userEvent.click(
		within(getAttachmentsSection(canvasElement)).getByRole("button", {
			name: "flaky-test-report.md",
		}),
	);
};

/** A text file whose preview did not load says why under its name. */
export const AttachmentTextFileLoadFailed: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getChatFileText").mockRejectedValue(
			mockApiError({ message: "Internal error reading the file." }),
		);
	},
	play: viewFlakyTestReport,
};

/** A text file the server no longer has cannot be viewed or downloaded. */
export const AttachmentTextFileExpired: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getChatFileText").mockRejectedValue(
			mockAxiosError({ message: "File not found.", status: 404 }),
		);
	},
	play: viewFlakyTestReport,
};
