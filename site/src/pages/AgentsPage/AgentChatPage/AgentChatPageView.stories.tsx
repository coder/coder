import type { Decorator, Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Outlet } from "react-router";
import {
	expect,
	fireEvent,
	fn,
	spyOn,
	userEvent,
	waitFor,
	within,
} from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import { getAuthorizationKey } from "#/api/queries/authCheck";
import {
	chatEntityKey,
	userCompactionThresholdsKey,
} from "#/api/queries/chats";
import { preferenceSettingsKey } from "#/api/queries/users";
import { workspacesKey } from "#/api/queries/workspaces";
import type * as TypesGen from "#/api/typesGenerated";
import type { ChatMessagePart } from "#/api/typesGenerated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { AGENT_BROWSER_APP_SLUG } from "#/modules/apps/apps";
import {
	MockChat,
	MockChatDiffStatus,
	MockChatQueuedMessage,
	MockChatQueuedMessageUnderEdit,
} from "#/testHelpers/chatEntities";
import {
	MockDefaultOrganization,
	MockGroup,
	MockOrganizationMember,
	MockOrganizationMember2,
	MockUserChatCompactionThresholds,
	MockUserOwner,
	MockUserPreferenceSettings,
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceApp,
	MockWorkspaceResource,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
	withProxyProvider,
	withWebSocket,
} from "#/testHelpers/storybook";
import { MessageScroller } from "#/vendor/message-scroller";
import type { ChatDetailError } from "../components/ChatConversation/chatError";
import { createChatStore } from "../components/ChatConversation/chatStore";
import { buildLongConversation } from "../components/ChatConversation/storyFixtures";
import type { EditingTarget } from "../components/ChatConversation/types";
import { LEFT_SIDEBAR_DEFAULT_WIDTH } from "../components/ChatsSidebar/sidebarWidth";
import { chatFullWidthStorageKey } from "../hooks/useChatFullWidth";
import { visibleSingletonTabsStorageKeyPrefix } from "../utils/rightPanelTabStorage";
import type { SingletonRightPanelTabId } from "../utils/rightPanelTabs";
import { lastActiveSidebarTabStorageKeyPrefix } from "../utils/sidebarTabStorage";
import {
	AgentChatPageLoadingView,
	AgentChatPageNotFoundView,
	AgentChatPageView,
} from "./AgentChatPageView";

// ---------------------------------------------------------------------------
// Shared constants & helpers
// ---------------------------------------------------------------------------
const AGENT_ID = "agent-detail-view-1";

const defaultModelID = "model-config-1";

const defaultModelOptions: ModelSelectorOption[] = [
	{
		id: defaultModelID,
		provider: "openai",
		model: "gpt-4o",
		displayName: "GPT-4o",
	},
];

const oneWeekAgo = new Date(Date.now() - 7 * 24 * 60 * 60 * 1000).toISOString();

const buildChat = (overrides: Partial<TypesGen.Chat> = {}): TypesGen.Chat => ({
	...MockChat,
	id: AGENT_ID,
	title: "Help me refactor",
	last_model_config_id: defaultModelID,
	created_at: oneWeekAgo,
	updated_at: oneWeekAgo,
	...overrides,
});

const buildEditing = (
	overrides: Partial<
		React.ComponentProps<typeof AgentChatPageView>["editing"]
	> = {},
) => ({
	chatInputRef: { current: null },
	editorInitialValue: "",
	initialEditorState: undefined,
	remountKey: 0,
	editingTarget: null as EditingTarget | null,
	editingFileBlocks: [] as readonly ChatMessagePart[],
	handleBeginHistoryEdit: fn(),
	handleCancelEdit: fn(),
	handleSendFromInput: fn(),
	handleContentChange: fn(),
	...overrides,
});

const buildGitWatcher = (): React.ComponentProps<
	typeof AgentChatPageView
>["gitWatcher"] => ({
	repositories: new Map(),
	everDirty: new Set(),
	hasReceivedChanges: true,
	refresh: fn().mockReturnValue(true),
});

const agentsRouting = [
	{ path: "/agents/:agentId", useStoryElement: true },
	{ path: "/agents", useStoryElement: true },
] satisfies [
	{ path: string; useStoryElement: boolean },
	...{ path: string; useStoryElement: boolean }[],
];

const collapsedSidebarRouter = reactRouterParameters({
	location: {
		path: `/agents/${AGENT_ID}`,
		pathParams: { agentId: AGENT_ID },
	},
	routing: [
		{
			path: "/",
			element: (
				<Outlet
					context={{
						isSidebarCollapsed: true,
						onToggleSidebarCollapsed: () => {},
						onExpandSidebar: () => {},
					}}
				/>
			),
			children: [
				{ path: "agents/:agentId", useStoryElement: true },
				{ path: "agents", useStoryElement: true },
			],
		},
	],
});

// ---------------------------------------------------------------------------
// Wrapper component.
//
// Storybook's composeStory deep-merges meta.args into every story.
// When meta.args contains many fn() mocks, Maps, and closure-bound
// stores the merge hangs the browser. This wrapper builds fresh
// default props on each render, accepting only the overrides each
// story cares about.
// ---------------------------------------------------------------------------
type StoryProps = Omit<
	Partial<React.ComponentProps<typeof AgentChatPageView>>,
	"editing" | "chat"
> & {
	editing?: Partial<React.ComponentProps<typeof AgentChatPageView>["editing"]>;
	chat?: Partial<TypesGen.Chat>;
};

const StoryAgentChatPageView: React.FC<StoryProps> = ({
	editing,
	chat,
	...overrides
}) => {
	const [defaultStore] = useState(() => createChatStore());
	const store = overrides.store ?? defaultStore;

	const props = {
		chat: buildChat(chat),
		persistedError: undefined as ChatDetailError | undefined,
		effectiveSelectedModel: defaultModelID,
		setSelectedModel: fn(),
		modelOptions: defaultModelOptions,
		modelCatalog: undefined,
		modelSelectorPlaceholder: "Select a model",
		hasModelOptions: true,
		isInputDisabled: false,
		isSubmissionPending: false,
		isInterruptPending: false,
		showSidebarPanel: false,
		onSetShowSidebarPanel: fn(),
		debugLoggingEnabled: false,
		openPreviewEnabled: false,
		gitWatcher: buildGitWatcher(),
		handleInterrupt: fn(),
		handleDeleteQueuedMessage: fn(),
		handlePromoteQueuedMessage: fn(),
		handleEditQueuedMessage: fn(),
		handleEndQueuedMessageEdit: fn(),
		queuedMessageUnderEditID: null,
		hasMoreMessages: false,
		isFetchingMoreMessages: false,
		hasFetchMoreError: false,
		onFetchMoreMessages: fn(async () => {}),
		mcpServers: [] as React.ComponentProps<
			typeof AgentChatPageView
		>["mcpServers"],
		selectedMCPServerIds: [] as React.ComponentProps<
			typeof AgentChatPageView
		>["selectedMCPServerIds"],
		onMCPSelectionChange: fn(),
		canConfigureAgentSetup: true,
		providerCount: 1,
		modelCount: 1,
		unsupportedProviderNames: [],
		onReasoningEffortChange: fn(),
		isModelCatalogLoading: false,
		onPlanModeToggle: fn(),
		isWorkspaceLoading: false,
		onImplementPlan: fn(),
		onSendAskUserQuestionResponse: fn(),
		urlTransform: (url: string) => url,
		...overrides,
		store,
		editing: buildEditing(editing),
	};
	return <AgentChatPageView {...props} />;
};

// ---------------------------------------------------------------------------
// Meta
// ---------------------------------------------------------------------------
const meta: Meta<typeof AgentChatPageView> = {
	title: "pages/AgentsPage/AgentChatPageView",
	component: AgentChatPageView,
	// Summary is the default tab and reads the chat, so mock it for the sidebar.
	// Cost needs no mock: these stories leave the aibridge feature off, so the
	// summary panel never requests it.
	beforeEach: () => {
		spyOn(API.experimental, "getChat").mockResolvedValue(buildChat());
		spyOn(API, "checkAuthorization").mockResolvedValue({
			canShareChat: false,
		});
	},
	decorators: [
		(Story) => (
			<MessageScroller.Provider autoScroll defaultScrollPosition="end">
				<Story />
			</MessageScroller.Provider>
		),
		withAuthProvider,
		withDashboardProvider,
		withProxyProvider(),
	],
	parameters: {
		layout: "fullscreen",
		user: MockUserOwner,
		queries: [
			{
				key: preferenceSettingsKey,
				data: MockUserPreferenceSettings,
			},
			{
				key: userCompactionThresholdsKey,
				data: MockUserChatCompactionThresholds,
			},
			{
				key: getAuthorizationKey({
					checks: {
						canShareChat: {
							object: {
								resource_type: "chat",
								owner_id: MockUserOwner.id,
								organization_id: MockChat.organization_id,
							},
							action: "share",
						},
					},
				}),
				data: { canShareChat: false },
			},
			{
				key: workspacesKey({ q: "owner:me", limit: 0 }),
				data: {
					workspaces: [],
					count: 0,
				} satisfies TypesGen.WorkspacesResponse,
			},
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/${AGENT_ID}`,
				pathParams: { agentId: AGENT_ID },
			},
			routing: agentsRouting,
		}),
	},
};

export default meta;
type Story = StoryObj<typeof AgentChatPageView>;

// ---------------------------------------------------------------------------
// AgentChatPageView stories
// ---------------------------------------------------------------------------

/** Basic conversation view with a chat title, workspace, and no archive. */
export const Default: Story = {
	render: () => <StoryAgentChatPageView />,
};

export const CachedModelsWithRefetchError: Story = {
	render: () => (
		<StoryAgentChatPageView
			modelCatalogError={new Error("Failed to refresh available models.")}
		/>
	),
};

/** Archived agent hides the composer and shows the read-only banner. */
export const Archived: Story = {
	render: () => (
		<StoryAgentChatPageView chat={{ archived: true }} isInputDisabled />
	),
};

export const OtherUserChatReadOnly: Story = {
	render: () => (
		<StoryAgentChatPageView
			chat={{
				owner_id: "other-user",
				owner_username: "OtherUser",
				owner_name: "Other User",
			}}
			isInputDisabled
		/>
	),
};

export const OtherUserChatUsernameFallback: Story = {
	render: () => (
		<StoryAgentChatPageView
			chat={{
				owner_id: "other-user",
				owner_username: "OtherUser",
				owner_name: undefined,
			}}
			isInputDisabled
		/>
	),
};

export const OtherUserChatOwnerFallback: Story = {
	render: () => (
		<StoryAgentChatPageView
			chat={{
				owner_id: "other-user",
				owner_username: undefined,
				owner_name: undefined,
			}}
			isInputDisabled
		/>
	),
};

/** Archived chats stay read-only without the owner banner. */
export const ArchivedOtherUserChat: Story = {
	render: () => (
		<StoryAgentChatPageView
			chat={{
				archived: true,
				owner_id: "other-user",
				owner_username: "OtherUser",
				owner_name: undefined,
			}}
			isInputDisabled
		/>
	),
};

export const QueuedForCapacityCommunityAdmin: Story = {
	parameters: {
		permissions: { viewAllLicenses: true },
	},
	render: () => <StoryAgentChatPageView chat={{ queued_for_capacity: true }} />,
};

export const QueuedForCapacityCommunityMember: Story = {
	render: () => <StoryAgentChatPageView chat={{ queued_for_capacity: true }} />,
};

export const QueuedForCapacityPremiumAdmin: Story = {
	parameters: {
		features: ["multiple_organizations"],
		permissions: { viewAllLicenses: true },
	},
	render: () => <StoryAgentChatPageView chat={{ queued_for_capacity: true }} />,
};

export const QueuedForCapacityPremiumMember: Story = {
	parameters: {
		features: ["multiple_organizations"],
	},
	render: () => <StoryAgentChatPageView chat={{ queued_for_capacity: true }} />,
};

export const QueuedForCapacityPremiumHardLimit: Story = {
	parameters: {
		features: [
			"multiple_organizations",
			{
				name: "agent_runtime_hours",
				limit: 3000,
				hard_limit: 4000,
				actual: 4000,
			},
		],
		permissions: { viewAllLicenses: true },
	},
	render: () => <StoryAgentChatPageView chat={{ queued_for_capacity: true }} />,
};

/** Shows the parent chat link in the top bar when a parent exists. */
export const WithParentChat: Story = {
	parameters: {
		queries: [
			{
				key: preferenceSettingsKey,
				data: MockUserPreferenceSettings,
			},
			{
				key: userCompactionThresholdsKey,
				data: MockUserChatCompactionThresholds,
			},
			{
				key: workspacesKey({ q: "owner:me", limit: 0 }),
				data: {
					workspaces: [],
					count: 0,
				} satisfies TypesGen.WorkspacesResponse,
			},
			{
				key: chatEntityKey("parent-chat-1"),
				data: buildChat({ id: "parent-chat-1", title: "Root agent" }),
			},
		],
	},
	render: () => (
		<StoryAgentChatPageView chat={{ parent_chat_id: "parent-chat-1" }} />
	),
};

/** Persisted error reason shown in the timeline area. */
export const WithError: Story = {
	render: () => (
		<StoryAgentChatPageView
			persistedError={{
				kind: "overloaded",
				message: "Anthropic is temporarily overloaded.",
				provider: "anthropic",
				retryable: true,
				statusCode: 529,
			}}
		/>
	),
};

/** Send is blocked while input stays editable for drafts. */
export const InputDisabled: Story = {
	render: () => <StoryAgentChatPageView isInputDisabled />,
};

/** Shows a sending/pending state for the input. */
export const SubmissionPending: Story = {
	render: () => <StoryAgentChatPageView isSubmissionPending />,
};

/** Right sidebar panel is open with diff status data. */
export const WithSidebarPanel: Story = {
	render: () => {
		const mockDiffStatus = {
			...MockChatDiffStatus,
			chat_id: AGENT_ID,
			pull_request_title: "fix: resolve race condition in workspace builds",
			additions: 42,
			deletions: 7,
			changed_files: 5,
		};
		return (
			<StoryAgentChatPageView
				showSidebarPanel
				chat={{ diff_status: mockDiffStatus, diff_statuses: [mockDiffStatus] }}
			/>
		);
	},
	beforeEach: () => {
		spyOn(API.experimental, "getChatDiffContents").mockResolvedValue({
			chat_id: AGENT_ID,
			diff: `diff --git a/src/main.ts b/src/main.ts
index abc1234..def5678 100644
--- a/src/main.ts
+++ b/src/main.ts
@@ -1,3 +1,5 @@
 import { start } from "./server";
+import { logger } from "./logger";
 const port = 3000;
+logger.info("Starting server...");
 start(port);`,
		});
	},
};

export const NarrowWithSidebarPanel: Story = {
	render: () => <StoryAgentChatPageView showSidebarPanel />,
	decorators: [
		(Story) => (
			<div
				data-testid="narrow-agents-layout"
				style={{
					display: "flex",
					height: "100vh",
					overflow: "hidden",
					width: 1024,
				}}
			>
				<div style={{ minWidth: 320, width: 320 }} />
				<div style={{ display: "flex", flex: 1, minWidth: 0 }}>
					<Story />
				</div>
			</div>
		),
	],
};

/**
 * Clicking the refresh button in the git panel invalidates the
 * cached PR diff contents so that React Query re-fetches from
 * the server.
 */
export const RefreshInvalidatesPRDiff: Story = {
	render: () => {
		const mockDiffStatus = {
			...MockChatDiffStatus,
			chat_id: AGENT_ID,
			pull_request_title: "fix: resolve race condition in workspace builds",
			additions: 42,
			deletions: 7,
			changed_files: 5,
		};
		return (
			<StoryAgentChatPageView
				showSidebarPanel
				chat={{ diff_status: mockDiffStatus, diff_statuses: [mockDiffStatus] }}
			/>
		);
	},
	beforeEach: () => {
		spyOn(API.experimental, "getChatDiffContents").mockResolvedValue({
			chat_id: AGENT_ID,
			diff: `diff --git a/src/main.ts b/src/main.ts
index abc1234..def5678 100644
--- a/src/main.ts
+++ b/src/main.ts
@@ -1,3 +1,5 @@
 import { start } from "./server";
+import { logger } from "./logger";
 const port = 3000;
+logger.info("Starting server...");
 start(port);`,
		});
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		// Summary is the default tab; switch to Git to view the PR diff.
		await userEvent.click(canvas.getByRole("tab", { name: "Git" }));

		// Wait for the initial diff fetch triggered by React Query.
		await waitFor(() => {
			expect(API.experimental.getChatDiffContents).toHaveBeenCalled();
		});
		const callsBefore = (
			API.experimental.getChatDiffContents as ReturnType<typeof fn>
		).mock.calls.length;

		// Click the refresh button in the git panel toolbar.
		const refreshButton = canvas.getByRole("button", { name: "Refresh" });
		await userEvent.click(refreshButton);

		// The query should be re-fetched, resulting in an additional call.
		await waitFor(() => {
			expect(
				(API.experimental.getChatDiffContents as ReturnType<typeof fn>).mock
					.calls.length,
			).toBeGreaterThan(callsBefore);
		});
	},
};

/** Left sidebar is collapsed. */
export const SidebarCollapsed: Story = {
	parameters: { reactRouter: collapsedSidebarRouter },
	render: () => <StoryAgentChatPageView />,
};

/** No model options available — shows a disabled status message. */
export const NoModelOptions: Story = {
	render: () => (
		<StoryAgentChatPageView
			hasModelOptions={false}
			modelOptions={[]}
			isInputDisabled
		/>
	),
};

export const MissingProviderAndModelSetup: Story = {
	render: () => (
		<StoryAgentChatPageView
			canConfigureAgentSetup
			chat={{ organization_id: MockDefaultOrganization.id }}
			providerCount={0}
			modelCount={0}
			hasModelOptions={false}
			modelOptions={[]}
			isInputDisabled
		/>
	),
};

export const MissingModelSetup: Story = {
	render: () => (
		<StoryAgentChatPageView
			canConfigureAgentSetup
			chat={{ organization_id: MockDefaultOrganization.id }}
			providerCount={1}
			modelCount={0}
			hasModelOptions={false}
			modelOptions={[]}
			isInputDisabled
		/>
	),
};

export const MissingProviderSetup: Story = {
	render: () => (
		<StoryAgentChatPageView
			canConfigureAgentSetup
			providerCount={0}
			modelCount={1}
		/>
	),
};

export const MemberNoModelsAvailable: Story = {
	render: () => (
		<StoryAgentChatPageView
			canConfigureAgentSetup={false}
			providerCount={0}
			modelCount={0}
			hasModelOptions={false}
			modelOptions={[]}
			isInputDisabled
		/>
	),
};

export const WithWorkspace: Story = {
	render: () => (
		<StoryAgentChatPageView
			workspace={MockWorkspace}
			workspaceAgent={MockWorkspaceAgent}
		/>
	),
};

// ---------------------------------------------------------------------------
// Workspace status pill stories
// ---------------------------------------------------------------------------

export const WorkspaceAgentStarting: Story = {
	render: () => (
		<StoryAgentChatPageView
			workspace={MockWorkspace}
			workspaceAgent={{
				...MockWorkspaceAgent,
				lifecycle_state: "starting",
			}}
		/>
	),
};

export const WorkspaceAgentCreated: Story = {
	render: () => (
		<StoryAgentChatPageView
			workspace={MockWorkspace}
			workspaceAgent={{
				...MockWorkspaceAgent,
				lifecycle_state: "created",
			}}
		/>
	),
};

export const WorkspaceAgentReady: Story = {
	render: () => (
		<StoryAgentChatPageView
			workspace={MockWorkspace}
			workspaceAgent={{
				...MockWorkspaceAgent,
				lifecycle_state: "ready",
			}}
		/>
	),
};

export const WorkspaceAgentStartError: Story = {
	render: () => (
		<StoryAgentChatPageView
			workspace={MockWorkspace}
			workspaceAgent={{
				...MockWorkspaceAgent,
				lifecycle_state: "start_error",
			}}
		/>
	),
};

export const WorkspaceAgentStartTimeout: Story = {
	render: () => (
		<StoryAgentChatPageView
			workspace={MockWorkspace}
			workspaceAgent={{
				...MockWorkspaceAgent,
				lifecycle_state: "start_timeout",
			}}
		/>
	),
};

export const WorkspaceNoAgent: Story = {
	render: () => (
		<StoryAgentChatPageView
			workspace={MockWorkspace}
			chat={{ workspace_id: MockWorkspace.id }}
			onWorkspaceChange={fn()}
		/>
	),
};

// ---------------------------------------------------------------------------
// AgentChatPageLoadingView stories
// ---------------------------------------------------------------------------

/** Default loading state with skeleton placeholders. */
export const Loading: Story = {
	render: () => (
		<AgentChatPageLoadingView
			inputRef={{ current: null }}
			initialValue=""
			initialEditorState={undefined}
			remountKey={0}
			onContentChange={fn()}
			isInputDisabled
			effectiveSelectedModel={defaultModelID}
			setSelectedModel={fn()}
			modelOptions={defaultModelOptions}
			modelSelectorPlaceholder="Select a model"
			hasModelOptions
			isModelCatalogLoading={false}
			planModeEnabled={false}
			onPlanModeToggle={fn()}
			showRightPanel={false}
		/>
	),
};

/** Loading state with the model selector populated. */
export const LoadingWithModelOptions: Story = {
	render: () => (
		<AgentChatPageLoadingView
			inputRef={{ current: null }}
			initialValue=""
			initialEditorState={undefined}
			remountKey={0}
			onContentChange={fn()}
			isInputDisabled={false}
			effectiveSelectedModel={defaultModelID}
			setSelectedModel={fn()}
			modelOptions={defaultModelOptions}
			modelSelectorPlaceholder="Select a model"
			hasModelOptions
			isModelCatalogLoading={false}
			planModeEnabled={false}
			onPlanModeToggle={fn()}
			showRightPanel={false}
		/>
	),
};
/** Loading state with the right panel pre-opened. */
export const LoadingWithRightPanel: Story = {
	render: () => (
		<AgentChatPageLoadingView
			inputRef={{ current: null }}
			initialValue=""
			initialEditorState={undefined}
			remountKey={0}
			onContentChange={fn()}
			isInputDisabled
			effectiveSelectedModel={defaultModelID}
			setSelectedModel={fn()}
			modelOptions={defaultModelOptions}
			modelSelectorPlaceholder="Select a model"
			hasModelOptions
			isModelCatalogLoading={false}
			planModeEnabled={false}
			onPlanModeToggle={fn()}
			showRightPanel
		/>
	),
};

/** Loading state with the left sidebar collapsed. */
export const LoadingSidebarCollapsed: Story = {
	parameters: { reactRouter: collapsedSidebarRouter },
	render: () => (
		<AgentChatPageLoadingView
			inputRef={{ current: null }}
			initialValue=""
			initialEditorState={undefined}
			remountKey={0}
			onContentChange={fn()}
			isInputDisabled
			effectiveSelectedModel={defaultModelID}
			setSelectedModel={fn()}
			modelOptions={defaultModelOptions}
			modelSelectorPlaceholder="Select a model"
			hasModelOptions
			isModelCatalogLoading={false}
			planModeEnabled={false}
			onPlanModeToggle={fn()}
			showRightPanel={false}
		/>
	),
};

// ---------------------------------------------------------------------------
// Helpers for seeding stores with messages
// ---------------------------------------------------------------------------

const buildMessageWithContent = (
	id: number,
	role: TypesGen.ChatMessageRole,
	content: TypesGen.ChatMessagePart[],
): TypesGen.ChatMessage => ({
	id,
	chat_id: AGENT_ID,
	created_at: new Date(Date.now() - (10 - id) * 60_000).toISOString(),
	role,
	content,
});

const buildMessage = (
	id: number,
	role: TypesGen.ChatMessageRole,
	text: string,
): TypesGen.ChatMessage =>
	buildMessageWithContent(id, role, [{ type: "text", text }]);

// A play function reruns on a module-level store, so it replaces the history
// a previous run left. A reset applies only above the last reset's version.
let replaceVersion = 0;
const replaceStoreMessages = (
	store: ReturnType<typeof createChatStore>,
	msgs: TypesGen.ChatMessage[],
) => {
	replaceVersion += 1;
	store.batch(() => {
		store.resetHistoryFrom(0, replaceVersion);
		store.upsertDurableMessages(msgs);
	});
};

const buildStoreWithMessages = (
	msgs: TypesGen.ChatMessage[],
	status: TypesGen.ChatStatus = "waiting",
	queuedMessages?: TypesGen.ChatQueuedMessage[],
) => {
	const store = createChatStore();
	store.upsertDurableMessages(msgs);
	store.applyServerChatStatus(status);
	if (queuedMessages) {
		store.setQueuedMessages(queuedMessages);
	}
	return store;
};

const scrollToHistory: Story["play"] = async ({ canvasElement }) => {
	const viewport = getViewport(within(canvasElement));
	await settleScroller();
	fireEvent.wheel(viewport, { deltaY: -500 });
	scrollTo(viewport, 0);
	await settleScroller();
};

const embeddedViewportStore = buildStoreWithMessages(
	buildLongConversation(AGENT_ID, 40),
);

/** Embedded chats stay within a block parent and scroll the transcript. */
export const EmbeddedViewport: Story = {
	decorators: [
		(Story) => (
			<div style={{ height: 412, overflow: "hidden", width: 900 }}>
				<Story />
			</div>
		),
	],
	render: () => <StoryAgentChatPageView store={embeddedViewportStore} />,
	play: scrollToHistory,
};

const overviewCardStore = buildStoreWithMessages(
	buildLongConversation(AGENT_ID, 12),
);

const mockOverviewCardChat: Partial<TypesGen.Chat> = {
	diff_statuses: [
		{ ...MockChatDiffStatus, chat_id: AGENT_ID, additions: 42, deletions: 7 },
	],
	children: [
		buildChat({
			id: "overview-sub-1",
			title: "Find the flaky queue test",
			status: "running",
			parent_chat_id: AGENT_ID,
		}),
	],
};

const mockOverviewCardGitWatcher: React.ComponentProps<
	typeof AgentChatPageView
>["gitWatcher"] = {
	...buildGitWatcher(),
	repositories: new Map([
		[
			"/home/coder/coder",
			{
				repo_root: "/home/coder/coder",
				branch: "ci/queue-only-jobs",
				unified_diff: [
					"diff --git a/ci.yaml b/ci.yaml",
					"--- a/ci.yaml",
					"+++ b/ci.yaml",
					"@@ -1,3 +1,4 @@",
					"-jobs: all",
					"+jobs: changed",
					"+queue: true",
				].join("\n"),
			},
		],
		[
			"/home/coder/docs",
			{ repo_root: "/home/coder/docs", branch: "main", unified_diff: "" },
		],
	]),
};

const overviewCardFrame =
	(chatWidth: number): Decorator =>
	(Story) => (
		<div style={{ display: "flex", height: 640, width: chatWidth }}>
			<Story />
		</div>
	);

/** Clears the full-width key before and after each story. */
const resetChatFullWidthStorage = () => {
	const reset = () => {
		localStorage.removeItem(chatFullWidthStorageKey);
	};
	reset();
	return reset;
};

const renderOverviewCardStory = () => (
	<StoryAgentChatPageView
		store={overviewCardStore}
		chat={mockOverviewCardChat}
		gitWatcher={mockOverviewCardGitWatcher}
	/>
);

const openOverview: Story["play"] = async ({ canvasElement }) => {
	await userEvent.click(
		await within(canvasElement).findByRole("button", {
			name: "Toggle overview",
		}),
	);
};

export const OverviewCardBesideTranscript: Story = {
	decorators: [overviewCardFrame(1920 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: resetChatFullWidthStorage,
	render: renderOverviewCardStory,
};

export const OverviewToggleTooltip: Story = {
	decorators: [overviewCardFrame(1920 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: resetChatFullWidthStorage,
	render: renderOverviewCardStory,
	play: async ({ canvasElement }) => {
		await userEvent.hover(
			await within(canvasElement).findByRole("button", {
				name: "Toggle overview",
			}),
		);
	},
};

/**
 * Below 72rem the card would cover the transcript, so it starts hidden and
 * the chat shows only its toggle, though the user left the card open.
 */
export const OverviewCardHiddenWhenNarrow: Story = {
	decorators: [overviewCardFrame(1280 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: resetChatFullWidthStorage,
	render: renderOverviewCardStory,
};

/**
 * The toggle shows the card on top of a narrow chat's transcript, which
 * keeps its full width underneath.
 */
export const OverviewCardOverNarrowTranscript: Story = {
	decorators: [overviewCardFrame(1280 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: resetChatFullWidthStorage,
	render: renderOverviewCardStory,
	play: openOverview,
};

const renderOverviewCardStoryWithRightPanel = () => (
	<StoryAgentChatPageView
		store={overviewCardStore}
		chat={mockOverviewCardChat}
		gitWatcher={mockOverviewCardGitWatcher}
		showSidebarPanel
	/>
);

/**
 * The open right panel leaves the chat at least 72rem, so the card stays
 * beside the transcript. The panel's toggle fills while the panel is open.
 */
export const OverviewCardBesideTranscriptWithRightPanel: Story = {
	decorators: [overviewCardFrame(2560 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: resetChatFullWidthStorage,
	render: renderOverviewCardStoryWithRightPanel,
};

/**
 * The open right panel leaves the chat less than 72rem, so the card starts
 * hidden. The toggle shows it on top of the transcript.
 */
export const OverviewCardOverTranscriptWithRightPanel: Story = {
	decorators: [overviewCardFrame(1920 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: resetChatFullWidthStorage,
	render: renderOverviewCardStoryWithRightPanel,
	play: openOverview,
};

/**
 * In the widths where the centered transcript would sit under the open card,
 * the transcript leaves the card's width clear on the right instead.
 */
export const OverviewCardReservesTranscript: Story = {
	decorators: [overviewCardFrame(72 * 16)],
	beforeEach: resetChatFullWidthStorage,
	render: renderOverviewCardStory,
};

/**
 * The loading view shows the card's skeleton and reserves the same space as
 * the loaded chat, so the transcript does not move when the chat loads.
 */
export const LoadingOverviewCardReservesTranscript: Story = {
	decorators: [overviewCardFrame(72 * 16)],
	beforeEach: resetChatFullWidthStorage,
	render: Loading.render,
};

const enableChatFullWidth = () => {
	const reset = resetChatFullWidthStorage();
	localStorage.setItem(chatFullWidthStorageKey, "true");
	return reset;
};

/**
 * A full-width transcript leaves no margin, so the card starts hidden and
 * the chat shows only its toggle, though the user left the card open.
 */
export const OverviewCardHiddenInFullWidth: Story = {
	decorators: [overviewCardFrame(1920 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: enableChatFullWidth,
	render: renderOverviewCardStory,
};

/** The toggle shows the card on top of a full-width transcript. */
export const OverviewCardOverFullWidthTranscript: Story = {
	decorators: [overviewCardFrame(1920 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: enableChatFullWidth,
	render: renderOverviewCardStory,
	play: openOverview,
};

const mockOverviewCardTwoPullRequestsChat: Partial<TypesGen.Chat> = {
	...mockOverviewCardChat,
	diff_status: { ...MockChatDiffStatus, chat_id: AGENT_ID },
	diff_statuses: [
		...(mockOverviewCardChat.diff_statuses ?? []),
		{
			...MockChatDiffStatus,
			chat_id: AGENT_ID,
			git_branch: "ci/cache-go-modules",
			pr_number: 4822,
			url: "https://github.com/coder/coder/pull/4822",
			pull_request_title: "ci: cache Go modules between jobs",
			additions: 18,
			deletions: 3,
		},
	],
};

const OverviewCardWithRightPanel: React.FC = () => {
	const [showSidebarPanel, setShowSidebarPanel] = useState(false);
	return (
		<StoryAgentChatPageView
			store={overviewCardStore}
			chat={mockOverviewCardTwoPullRequestsChat}
			gitWatcher={mockOverviewCardGitWatcher}
			showSidebarPanel={showSidebarPanel}
			onSetShowSidebarPanel={setShowSidebarPanel}
		/>
	);
};

/**
 * A pull request row opens the right panel on that pull request, not on
 * the primary one.
 */
export const OverviewCardOpensPullRequest: Story = {
	decorators: [overviewCardFrame(1920 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: () => {
		spyOn(API.experimental, "getChatDiffContents").mockResolvedValue({
			chat_id: AGENT_ID,
		});
		const reset = resetChatFullWidthStorage();
		localStorage.removeItem(sidebarTabStorageKey);
		return () => {
			reset();
			localStorage.removeItem(sidebarTabStorageKey);
		};
	},
	render: () => <OverviewCardWithRightPanel />,
	play: async ({ canvasElement }) => {
		const card = await within(canvasElement).findByRole("complementary", {
			name: "Overview",
		});
		await userEvent.click(within(card).getByRole("button", { name: /#4822/ }));
	},
};

/** The user hid the card, so a wide chat shows only its toggle. */
export const OverviewCardHiddenByUser: Story = {
	decorators: [overviewCardFrame(1920 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: resetChatFullWidthStorage,
	parameters: {
		queries: [
			{
				key: preferenceSettingsKey,
				data: {
					...MockUserPreferenceSettings,
					agent_chat_overview_open: false,
				} satisfies TypesGen.UserPreferenceSettings,
			},
			{
				key: userCompactionThresholdsKey,
				data: MockUserChatCompactionThresholds,
			},
			{
				key: workspacesKey({ q: "owner:me", limit: 0 }),
				data: {
					workspaces: [],
					count: 0,
				} satisfies TypesGen.WorkspacesResponse,
			},
		],
	},
	render: renderOverviewCardStory,
};

/**
 * While the saved preference loads, a wide chat shows only the toggle, so a
 * card the user hid does not flash.
 */
export const OverviewCardHiddenWhilePreferenceLoads: Story = {
	decorators: [overviewCardFrame(1920 - LEFT_SIDEBAR_DEFAULT_WIDTH)],
	beforeEach: () => {
		spyOn(API, "getUserPreferenceSettings").mockReturnValue(
			new Promise(() => {}),
		);
		return resetChatFullWidthStorage();
	},
	parameters: {
		queries: [
			{
				key: userCompactionThresholdsKey,
				data: MockUserChatCompactionThresholds,
			},
			{
				key: workspacesKey({ q: "owner:me", limit: 0 }),
				data: {
					workspaces: [],
					count: 0,
				} satisfies TypesGen.WorkspacesResponse,
			},
		],
	},
	render: renderOverviewCardStory,
};

const otherUserActionMessages: TypesGen.ChatMessage[] = [
	buildMessage(1, "user", "Please review this plan."),
	buildMessageWithContent(2, "assistant", [
		{ type: "text", text: "I prepared a plan." },
		{
			type: "tool-call",
			tool_call_id: "other-user-plan",
			tool_name: "propose_plan",
			args: { path: "/home/coder/PLAN.md" },
		},
		{
			type: "tool-result",
			tool_call_id: "other-user-plan",
			tool_name: "propose_plan",
			result: {
				file_id: "other-user-plan-file",
				content: "# Plan\n\n1. Keep this chat read-only.",
			},
		},
	]),
];

export const OtherUserChatHidesInlineActions: Story = {
	render: () => (
		<StoryAgentChatPageView
			chat={{
				owner_id: "other-user",
				owner_username: "OtherUser",
				owner_name: "Other User",
			}}
			isInputDisabled
			onImplementPlan={fn()}
			store={buildStoreWithMessages(otherUserActionMessages)}
		/>
	),
};

// ---------------------------------------------------------------------------
// Editing flow stories
// ---------------------------------------------------------------------------

const editingMessages = [
	buildMessage(1, "user", "Say hi back"),
	buildMessage(2, "assistant", "Hi!"),
	buildMessage(3, "user", "Now tell me a joke"),
	buildMessage(
		4,
		"assistant",
		"Why did the developer quit? Because they didn't get arrays.",
	),
	buildMessage(5, "user", "That was terrible, try again"),
];

/** Editing a message in the middle of the conversation — shows the warning
 *  border on the edited message, faded subsequent messages, and the editing
 *  banner + outline on the chat input. */
export const EditingMessage: Story = {
	render: () => (
		<StoryAgentChatPageView
			store={buildStoreWithMessages(editingMessages)}
			editing={{
				editingTarget: { kind: "history", id: 3 },
				editorInitialValue: "Now tell me a joke",
			}}
		/>
	),
};

const mockPausedQueue: TypesGen.ChatQueuedMessage[] = [
	{
		...MockChatQueuedMessageUnderEdit,
		id: 1,
		content: [{ type: "text", text: "Run the migrations" }],
	},
	{
		...MockChatQueuedMessage,
		id: 2,
		content: [{ type: "text", text: "Start the dev server" }],
	},
];

/** The turn completed while the queue head was under edit. Cancel edit on
 *  the head sends it, and a send from the composer is queued. */
export const PausedAtQueuedEdit: Story = {
	render: () => (
		<StoryAgentChatPageView
			store={buildStoreWithMessages(editingMessages, "paused", mockPausedQueue)}
			chat={{ status: "paused" }}
			queuedMessageUnderEditID={1}
		/>
	),
};

/** The composer is editing the paused chat's queue head. */
export const EditingQueuedMessageWhilePaused: Story = {
	render: () => (
		<StoryAgentChatPageView
			store={buildStoreWithMessages(editingMessages, "paused", mockPausedQueue)}
			chat={{ status: "paused" }}
			queuedMessageUnderEditID={1}
			editing={{
				editingTarget: { kind: "queued", id: 1 },
				editorInitialValue: "Run the migrations",
			}}
		/>
	),
};

// ---------------------------------------------------------------------------
// AgentChatPageNotFoundView stories
// ---------------------------------------------------------------------------

/** Shows the "Chat not found" message. */
export const NotFound: Story = {
	render: () => <AgentChatPageNotFoundView />,
};

/** "Chat not found" with the left sidebar collapsed. */
export const NotFoundSidebarCollapsed: Story = {
	parameters: { reactRouter: collapsedSidebarRouter },
	render: () => <AgentChatPageNotFoundView />,
};

// ---------------------------------------------------------------------------
// Transcript scrolling stories
// ---------------------------------------------------------------------------

const scrollStoryDecorators: Decorator[] = [
	(Story) => (
		<div
			style={{
				height: "600px",
				display: "flex",
				flexDirection: "column",
			}}
		>
			<Story />
		</div>
	),
];

const getViewport = (canvas: ReturnType<typeof within>) =>
	canvas.getByRole("region", { name: "Messages" });

const waitForScrollOverflow = async (viewport: HTMLElement) => {
	await waitFor(() => {
		expect(viewport.scrollHeight).toBeGreaterThan(viewport.clientHeight);
	});
};

/** The scroller commits its state on an animation frame. */
const settleScroller = async () => {
	await new Promise<void>((resolve) => {
		requestAnimationFrame(() => {
			requestAnimationFrame(() => {
				resolve();
			});
		});
	});
};

const scrollTo = (viewport: HTMLElement, scrollTop: number) => {
	viewport.scrollTop = scrollTop;
	fireEvent.scroll(viewport);
};
/** Helper that extracts the current messages array from a store. */
const getStoreMessages = (
	store: ReturnType<typeof createChatStore>,
): TypesGen.ChatMessage[] => {
	const snapshot = store.getSnapshot();
	const messages: TypesGen.ChatMessage[] = [];
	for (const id of snapshot.orderedMessageIDs) {
		const message = snapshot.messagesByID.get(id);
		if (message) {
			messages.push(message);
		}
	}
	return messages;
};

const prependOlderMessages = (
	store: ReturnType<typeof createChatStore>,
	count: number,
) => {
	const existing = getStoreMessages(store);
	const oldestID = existing[0]?.id ?? 1;
	const olderMessages = Array.from({ length: count }, (_, index) => {
		const id = oldestID - count + index;
		const role: TypesGen.ChatMessageRole = id % 2 === 0 ? "assistant" : "user";
		const text =
			role === "user"
				? `Older question ${Math.abs(id)}.`
				: `Older answer ${Math.abs(id)}.`;
		return buildMessage(id, role, text);
	});
	store.upsertDurableMessages(olderMessages);
};

const singleRenderStore = buildStoreWithMessages([
	buildMessage(1, "user", "Only rendered once"),
	buildMessage(2, "assistant", "Understood."),
]);

/** Every prompt renders exactly one row: no sticky copy trails the original. */
export const UserPromptsRenderOnce: Story = {
	parameters: { pixel: { exclude: true } },
	decorators: scrollStoryDecorators,
	render: () => <StoryAgentChatPageView store={singleRenderStore} />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		expect(canvas.getAllByText("Only rendered once")).toHaveLength(1);
		expect(canvas.getAllByTestId("chat-message-message:1")).toHaveLength(1);
	},
};

/** The reader can jump to an error below the visible transcript. */
export const ErrorBelowViewport: Story = {
	decorators: scrollStoryDecorators,
	render: () => (
		<StoryAgentChatPageView
			chat={{ status: "error" }}
			store={buildStoreWithMessages(
				buildLongConversation(AGENT_ID, 20),
				"error",
			)}
			persistedError={{ kind: "generic", message: "Message rejected." }}
		/>
	),
	play: scrollToHistory,
};

const startEdgeStore = buildStoreWithMessages(
	buildLongConversation(AGENT_ID, 40).slice(1),
);

const streamCompletionStore = buildStoreWithMessages(
	buildLongConversation(AGENT_ID, 40),
);

let releaseStartEdgeFetch: (() => void) | undefined;
let startEdgeFetchGate: Promise<void>;
const startEdgeFetchSpy = fn(async () => {
	await startEdgeFetchGate;
	prependOlderMessages(startEdgeStore, 10);
});

/** Reaching the start of the loaded history requests the previous page once. */
export const ReachingTheStartLoadsEarlierMessages: Story = {
	parameters: { pixel: { exclude: true } },
	decorators: scrollStoryDecorators,
	beforeEach: () => {
		startEdgeFetchGate = new Promise<void>((resolve) => {
			releaseStartEdgeFetch = resolve;
		});
	},
	render: () => (
		<StoryAgentChatPageView
			store={startEdgeStore}
			hasMoreMessages
			onFetchMoreMessages={startEdgeFetchSpy}
		/>
	),
	play: async ({ canvasElement }) => {
		replaceStoreMessages(
			startEdgeStore,
			buildLongConversation(AGENT_ID, 40).slice(1),
		);
		startEdgeStore.applyServerChatStatus("waiting");
		startEdgeFetchSpy.mockClear();
		const canvas = within(canvasElement);
		const viewport = getViewport(canvas);

		await waitForScrollOverflow(viewport);
		await settleScroller();
		expect(startEdgeFetchSpy).not.toHaveBeenCalled();

		const marker = canvas.getByTestId("chat-message-message:2");
		fireEvent.wheel(viewport, { deltaY: -100 });
		scrollTo(viewport, 0);
		await waitFor(() => {
			expect(startEdgeFetchSpy).toHaveBeenCalledTimes(1);
		});
		const markerOffset =
			marker.getBoundingClientRect().top - viewport.getBoundingClientRect().top;
		releaseStartEdgeFetch?.();

		await waitFor(() => {
			expect(canvas.getByTestId("chat-message-message:1")).toBeInTheDocument();
		});
		await settleScroller();
		expect(
			Math.abs(
				marker.getBoundingClientRect().top -
					viewport.getBoundingClientRect().top -
					markerOffset,
			),
		).toBeLessThan(4);
	},
};

/** Saving a streamed reply must not jump back to the oldest message. */
export const StreamCompletionKeepsViewportPosition: Story = {
	parameters: { pixel: { exclude: true } },
	decorators: scrollStoryDecorators,
	render: () => <StoryAgentChatPageView store={streamCompletionStore} />,
	play: async ({ canvasElement }) => {
		replaceStoreMessages(
			streamCompletionStore,
			buildLongConversation(AGENT_ID, 40),
		);
		streamCompletionStore.applyServerChatStatus("waiting");
		const canvas = within(canvasElement);
		const viewport = getViewport(canvas);

		await waitForScrollOverflow(viewport);
		await settleScroller();

		// Sit at the live edge; the oldest message is scrolled above the viewport.
		scrollTo(viewport, viewport.scrollHeight);
		await settleScroller();
		const oldest = canvas.getByTestId("chat-message-message:1");
		const oldestAboveViewport = () =>
			oldest.getBoundingClientRect().bottom <=
			viewport.getBoundingClientRect().top;
		expect(oldestAboveViewport()).toBe(true);

		// A new turn begins: the prompt is appended and the assistant starts
		// streaming into the live row.
		streamCompletionStore.batch(() => {
			streamCompletionStore.upsertDurableMessages([
				buildMessage(41, "user", "Final question."),
			]);
			streamCompletionStore.applyServerChatStatus("running");
			streamCompletionStore.applyMessageParts([
				{ type: "text", text: "Streaming the final answer." },
			]);
		});
		// The live assistant row mounts under its ephemeral key.
		await waitFor(() => {
			expect(
				canvas.getByTestId("chat-message-live-assistant"),
			).toBeInTheDocument();
		});
		await settleScroller();

		// The durable assistant row replaces the live row, then the turn ends.
		streamCompletionStore.batch(() => {
			streamCompletionStore.upsertDurableMessages([
				buildMessage(42, "assistant", "Streaming the final answer."),
			]);
			streamCompletionStore.clearStreamState();
			streamCompletionStore.applyServerChatStatus("waiting");
		});
		await waitFor(() => {
			expect(canvas.getByTestId("chat-message-message:42")).toBeInTheDocument();
		});
		await settleScroller();

		// The viewport never jumped back to the oldest message.
		expect(oldestAboveViewport()).toBe(true);
	},
};

const thinkingShiftStore = buildStoreWithMessages(
	buildLongConversation(AGENT_ID, 40),
);

/**
 * The Thinking indicator must hand off to streaming text without collapsing
 * the live row for a frame. The anchored prompt must not move.
 */
export const ThinkingHandoffKeepsPromptPosition: Story = {
	parameters: { pixel: { exclude: true } },
	decorators: scrollStoryDecorators,
	render: () => <StoryAgentChatPageView store={thinkingShiftStore} />,
	play: async ({ canvasElement }) => {
		replaceStoreMessages(
			thinkingShiftStore,
			buildLongConversation(AGENT_ID, 40),
		);
		thinkingShiftStore.applyServerChatStatus("waiting");
		const canvas = within(canvasElement);
		const viewport = getViewport(canvas);
		await waitForScrollOverflow(viewport);
		await settleScroller();
		scrollTo(viewport, viewport.scrollHeight);
		await settleScroller();

		// Begin a turn: the prompt is appended and the chat goes running, so
		// the live row shows the Thinking indicator with no stream output yet.
		thinkingShiftStore.batch(() => {
			thinkingShiftStore.upsertDurableMessages([
				buildMessage(41, "user", "Follow-up question."),
			]);
			thinkingShiftStore.applyServerChatStatus("running");
		});
		await canvas.findByTestId("chat-message-live-assistant");
		await canvas.findByTestId("live-activity-slot");
		await settleScroller();

		const prompt = canvas.getByTestId("chat-message-message:41");
		const liveRow = canvas.getByTestId("chat-message-live-assistant");
		const promptTop = () =>
			prompt.getBoundingClientRect().top - viewport.getBoundingClientRect().top;
		// Capture the baseline while the Thinking indicator is shown: the bug
		// shrank the live row below this for one frame when the first chunk
		// arrived. Guard against a degenerate unpainted baseline so the height
		// assertion below cannot silently become a tautology.
		const anchoredTop = promptTop();
		const thinkingHeight = liveRow.getBoundingClientRect().height;
		expect(thinkingHeight).toBeGreaterThan(0);

		// The first stream chunk replaces the Thinking indicator with text. The
		// live row must never shrink below its Thinking-indicator height, so the
		// anchored prompt and everything above it must stay put. Position uses a
		// tolerance because rect tops are fractional; a 24px drop is 6x it.
		thinkingShiftStore.applyMessageParts([
			{ type: "text", text: "Here is the start of the answer." },
		]);
		for (let i = 0; i < 6; i++) {
			expect(liveRow.getBoundingClientRect().height).toBeGreaterThanOrEqual(
				thinkingHeight,
			);
			expect(Math.abs(promptTop() - anchoredTop)).toBeLessThan(4);
			await new Promise<void>((r) => requestAnimationFrame(() => r()));
		}
	},
};

const underflowFetchSpy = fn();

const UnderflowPaginationStory: React.FC = () => {
	const [store] = useState(() =>
		buildStoreWithMessages([
			buildMessage(9, "assistant", "The newest loaded message. ".repeat(6)),
		]),
	);
	const [loadedPages, setLoadedPages] = useState(0);
	const [isFetching, setIsFetching] = useState(false);

	const completePage = () => {
		const nextPage = loadedPages + 1;
		store.upsertDurableMessages([
			buildMessage(
				9 - nextPage,
				nextPage % 2 === 1 ? "user" : "assistant",
				`Loaded underflow page ${nextPage}. `.repeat(20),
			),
		]);
		setLoadedPages(nextPage);
		setIsFetching(false);
	};

	return (
		<div className="flex h-150 flex-col">
			<StoryAgentChatPageView
				store={store}
				hasMoreMessages={loadedPages < 2}
				isFetchingMoreMessages={isFetching}
				onFetchMoreMessages={async () => {
					underflowFetchSpy();
					setIsFetching(true);
				}}
			/>
			<button type="button" disabled={!isFetching} onClick={completePage}>
				Complete history page
			</button>
		</div>
	);
};

/**
 * A transcript that does not fill the viewport keeps asking for history, one
 * page at a time, until it overflows or the history ends.
 */
export const ShortTranscriptLoadsUntilHistoryIsExhausted: Story = {
	parameters: { pixel: { exclude: true } },
	beforeEach: () => {
		underflowFetchSpy.mockClear();
	},
	render: () => <UnderflowPaginationStory />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const completePage = canvas.getByRole("button", {
			name: "Complete history page",
		});

		await waitFor(() => {
			expect(underflowFetchSpy).toHaveBeenCalledTimes(1);
			expect(
				canvas.getByRole("status", { name: "Loading earlier messages" }),
			).toBeVisible();
		});
		scrollTo(getViewport(canvas), 0);
		expect(underflowFetchSpy).toHaveBeenCalledTimes(1);

		await userEvent.click(completePage);
		await waitFor(() => {
			expect(canvas.getByText(/Loaded underflow page 1\./)).toBeVisible();
			expect(underflowFetchSpy).toHaveBeenCalledTimes(2);
		});

		await userEvent.click(completePage);
		await waitFor(() => {
			expect(canvas.getByText(/Loaded underflow page 2\./)).toBeVisible();
			expect(
				canvas.queryByRole("status", { name: "Loading earlier messages" }),
			).not.toBeInTheDocument();
		});
		expect(underflowFetchSpy).toHaveBeenCalledTimes(2);
	},
};

const retryFetchSpy = fn();

const RetryPaginationStory: React.FC = () => {
	const [store] = useState(() =>
		buildStoreWithMessages(buildLongConversation(AGENT_ID, 40)),
	);
	const [hasError, setHasError] = useState(true);
	const [isFetching, setIsFetching] = useState(false);

	const completePage = () => {
		prependOlderMessages(store, 4);
		setIsFetching(false);
	};

	return (
		<div className="flex h-150 flex-col">
			<StoryAgentChatPageView
				store={store}
				hasMoreMessages
				isFetchingMoreMessages={isFetching}
				hasFetchMoreError={hasError}
				onFetchMoreMessages={async () => {
					retryFetchSpy();
					setHasError(false);
					setIsFetching(true);
				}}
			/>
			<button type="button" disabled={!isFetching} onClick={completePage}>
				Complete retry page
			</button>
		</div>
	);
};

/**
 * A failed history request stops the automatic loading and offers a retry that
 * keyboard users can reach.
 */
export const FailedHistoryPageOffersKeyboardRetry: Story = {
	parameters: { pixel: { exclude: true } },
	beforeEach: () => {
		retryFetchSpy.mockClear();
	},
	render: () => <RetryPaginationStory />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const viewport = getViewport(canvas);
		const retry = canvas.getByRole("button", {
			name: "Retry loading earlier messages",
		});

		scrollTo(viewport, 0);
		await settleScroller();
		expect(retry).toBeVisible();
		expect(retryFetchSpy).not.toHaveBeenCalled();

		retry.focus();
		expect(retry).toHaveFocus();
		await userEvent.keyboard("{Enter}");

		await waitFor(() => {
			expect(retryFetchSpy).toHaveBeenCalledTimes(1);
			expect(
				canvas.getByRole("status", { name: "Loading earlier messages" }),
			).toBeVisible();
		});

		await userEvent.click(
			canvas.getByRole("button", { name: "Complete retry page" }),
		);
		await waitFor(() => {
			expect(canvas.getByText("Older question 3.")).toBeInTheDocument();
		});
	},
};

/**
 * Selecting the Terminal tab in the sidebar must move keyboard focus into
 * the terminal so typing goes there, not the chat input.
 */
export const TerminalFocusOnTabSwitch: Story = {
	parameters: {
		pixel: { exclude: true },
		webSocket: [],
	},
	decorators: [withWebSocket],
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={MockWorkspace}
			workspaceAgent={MockWorkspaceAgent}
		/>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		// Sidebar defaults to Summary; this story drives the Terminal tab instead.
		const terminalTab = await canvas.findByRole("tab", { name: "Terminal" });

		// 1. Click the Terminal tab.
		await userEvent.click(terminalTab);

		// Wait for the terminal container to appear.
		const terminalContainer = await waitFor(() => {
			const el = canvas.getByTestId("agents-sidebar-terminal");
			expect(el).toBeVisible();
			return el;
		});

		const terminal = within(terminalContainer);
		await waitFor(
			() => {
				expect(
					terminal.getByRole("textbox", { name: "Terminal input" }),
				).toHaveFocus();
			},
			{ timeout: 3000 },
		);

		// 2. Switch to Git, then back to Terminal.
		const gitTab = canvas.getByRole("tab", { name: "Git" });
		await userEvent.click(gitTab);
		await userEvent.click(terminalTab);

		// Focus should return to the terminal input.
		await waitFor(
			() => {
				expect(
					terminal.getByRole("textbox", { name: "Terminal input" }),
				).toHaveFocus();
			},
			{ timeout: 3000 },
		);
	},
};

const sidebarTabStorageKey = `${lastActiveSidebarTabStorageKeyPrefix}${AGENT_ID}`;

/**
 * When localStorage contains a persisted tab ID for this chat, the sidebar
 * should restore it on mount. Seed localStorage with "git" and verify that
 * the Git tab is selected instead of the default Summary tab.
 */
export const RestoresPersistedSidebarTab: Story = {
	beforeEach: () => {
		localStorage.setItem(sidebarTabStorageKey, "git");
		return () => {
			localStorage.removeItem(sidebarTabStorageKey);
		};
	},
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={MockWorkspace}
			workspaceAgent={MockWorkspaceAgent}
		/>
	),
};

/**
 * Clicking a sidebar tab persists the selection to localStorage so that
 * it is restored across session switches.
 */
export const PersistsSidebarTabClick: Story = {
	beforeEach: () => {
		localStorage.removeItem(sidebarTabStorageKey);
		return () => {
			localStorage.removeItem(sidebarTabStorageKey);
		};
	},
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={MockWorkspace}
			workspaceAgent={MockWorkspaceAgent}
		/>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await waitFor(() => {
			const summaryTab = canvas.getByRole("tab", { name: "Summary" });
			expect(summaryTab).toHaveAttribute("aria-selected", "true");
		});

		const gitTab = canvas.getByRole("tab", { name: "Git" });
		await userEvent.click(gitTab);

		await waitFor(() => {
			expect(gitTab).toHaveAttribute("aria-selected", "true");
		});

		expect(localStorage.getItem(sidebarTabStorageKey)).toBe("git");
	},
};

/**
 * When localStorage holds an unavailable tab ID (e.g. `"terminal"` while the
 * workspace is stopped), the sidebar falls back to the first available tab
 * (Summary) while preserving the stored value for when the tab reappears.
 * Guards the `getEffectiveTabId` contract: it only reads `sidebarTabId`, never
 * writes back, so restore-after-recovery cannot silently break.
 */
export const PreservesUnavailableSidebarTab: Story = {
	beforeEach: () => {
		localStorage.setItem(sidebarTabStorageKey, "terminal");
		return () => {
			localStorage.removeItem(sidebarTabStorageKey);
		};
	},
	render: () => <StoryAgentChatPageView showSidebarPanel />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await waitFor(() => {
			const summaryTab = canvas.getByRole("tab", { name: "Summary" });
			expect(summaryTab).toHaveAttribute("aria-selected", "true");
		});

		expect(canvas.queryByRole("tab", { name: "Terminal" })).toBeNull();

		expect(localStorage.getItem(sidebarTabStorageKey)).toBe("terminal");
	},
};

const mockAgentBrowserApp: TypesGen.WorkspaceApp = {
	...MockWorkspaceApp,
	id: "agent-browser-app",
	slug: AGENT_BROWSER_APP_SLUG,
	display_name: "agent-browser",
	health: "healthy",
};

const mockAgentWithBrowserApp: TypesGen.WorkspaceAgent = {
	...MockWorkspaceAgent,
	apps: [...MockWorkspaceAgent.apps, mockAgentBrowserApp],
};

const singletonTabsStorageKey = `${visibleSingletonTabsStorageKeyPrefix}${AGENT_ID}`;

/**
 * Singleton panels start hidden, so a story that needs a visible Browser,
 * Desktop, or Debug tab seeds the per-chat storage entry before mount.
 */
const seedVisibleSingletonTabs = (
	tabIds: readonly SingletonRightPanelTabId[],
) => {
	localStorage.setItem(singletonTabsStorageKey, JSON.stringify(tabIds));
	return () => {
		localStorage.removeItem(singletonTabsStorageKey);
	};
};

const clearVisibleSingletonTabs = () => {
	localStorage.removeItem(singletonTabsStorageKey);
	return () => {
		localStorage.removeItem(singletonTabsStorageKey);
	};
};

const openAddPanelMenu = async (canvas: ReturnType<typeof within>) => {
	await userEvent.click(canvas.getByLabelText("Add panel"));
};

export const BrowserTabForHealthyAgentBrowserApp: Story = {
	beforeEach: () => seedVisibleSingletonTabs(["browser"]),
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={MockWorkspace}
			workspaceAgent={mockAgentWithBrowserApp}
		/>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const browserTab = await canvas.findByRole("tab", { name: "Browser" });

		await userEvent.click(browserTab);
	},
};

export const BrowserTabForHealthDisabledAgentBrowserApp: Story = {
	beforeEach: () => seedVisibleSingletonTabs(["browser"]),
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={MockWorkspace}
			workspaceAgent={{
				...MockWorkspaceAgent,
				apps: [{ ...mockAgentBrowserApp, health: "disabled" }],
			}}
		/>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const browserTab = await canvas.findByRole("tab", { name: "Browser" });
		await userEvent.click(browserTab);
	},
};

export const NoBrowserTabForUnhealthyAgentBrowserApp: Story = {
	// Seed the saved choice so the assertion proves the health gate hides
	// the tab, instead of passing because panels start hidden.
	beforeEach: () => seedVisibleSingletonTabs(["browser"]),
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={MockWorkspace}
			workspaceAgent={{
				...MockWorkspaceAgent,
				apps: [{ ...mockAgentBrowserApp, health: "unhealthy" }],
			}}
		/>
	),
};

export const NoBrowserTabForAppOnNonBoundAgent: Story = {
	// Seed the saved choice so the assertion proves the agent-binding gate
	// hides the tab, instead of passing because panels start hidden.
	beforeEach: () => seedVisibleSingletonTabs(["browser"]),
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={{
				...MockWorkspace,
				latest_build: {
					...MockWorkspace.latest_build,
					resources: [
						{
							...MockWorkspaceResource,
							agents: [
								MockWorkspaceAgent,
								{
									...mockAgentWithBrowserApp,
									id: "other-agent",
									name: "other-agent",
								},
							],
						},
					],
				},
			}}
			workspaceAgent={MockWorkspaceAgent}
		/>
	),
};

export const PreservesUnavailableBrowserTab: Story = {
	beforeEach: () => {
		localStorage.setItem(sidebarTabStorageKey, "browser");
		return () => {
			localStorage.removeItem(sidebarTabStorageKey);
		};
	},
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={MockWorkspace}
			workspaceAgent={MockWorkspaceAgent}
		/>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await waitFor(() => {
			const summaryTab = canvas.getByRole("tab", { name: "Summary" });
			expect(summaryTab).toHaveAttribute("aria-selected", "true");
		});

		expect(canvas.queryByRole("tab", { name: "Browser" })).toBeNull();

		expect(localStorage.getItem(sidebarTabStorageKey)).toBe("browser");
	},
};

const renderWithSingletonSupport = () => (
	<StoryAgentChatPageView
		showSidebarPanel
		debugLoggingEnabled
		workspace={MockWorkspace}
		workspaceAgent={mockAgentWithBrowserApp}
		desktopChatId={AGENT_ID}
	/>
);

export const SingletonPanelsHiddenByDefault: Story = {
	beforeEach: clearVisibleSingletonTabs,
	render: renderWithSingletonSupport,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await canvas.findByRole("tab", { name: "Summary" });

		await openAddPanelMenu(canvas);
		for (const label of ["Browser", "Desktop", "Debug"]) {
			await body.findByRole("menuitemcheckbox", { name: label });
		}
	},
};

export const TogglesSingletonPanelFromDropdown: Story = {
	beforeEach: clearVisibleSingletonTabs,
	render: renderWithSingletonSupport,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await canvas.findByRole("tab", { name: "Summary" });

		await openAddPanelMenu(canvas);
		await userEvent.click(
			await body.findByRole("menuitemcheckbox", { name: "Browser" }),
		);

		const browserTab = await canvas.findByRole("tab", { name: "Browser" });
		await waitFor(() => {
			expect(browserTab).toHaveAttribute("aria-selected", "true");
		});
		expect(
			canvas.getByRole("button", { name: "Close Browser tab" }),
		).toBeVisible();
		expect(localStorage.getItem(singletonTabsStorageKey)).toBe('["browser"]');

		await openAddPanelMenu(canvas);
		expect(
			await body.findByRole("menuitemcheckbox", { name: "Browser" }),
		).toHaveAttribute("aria-checked", "true");

		// Select another tab first: closing the active singleton selects a
		// neighbor, and "Closes Active Singleton Panel" covers that path.
		await userEvent.keyboard("{Escape}");
		// The open menu marks the rest of the page aria-hidden, so wait for it
		// to close before reaching a tab.
		await waitFor(() => {
			expect(
				body.queryByRole("menuitemcheckbox", { name: "Browser" }),
			).toBeNull();
		});
		await userEvent.click(canvas.getByRole("tab", { name: "Git" }));

		await openAddPanelMenu(canvas);
		await userEvent.click(
			await body.findByRole("menuitemcheckbox", { name: "Browser" }),
		);
		await waitFor(() => {
			expect(canvas.queryByRole("tab", { name: "Browser" })).toBeNull();
		});
		expect(localStorage.getItem(singletonTabsStorageKey)).toBe("[]");
	},
};

export const ClosesActiveSingletonPanel: Story = {
	beforeEach: () => seedVisibleSingletonTabs(["browser", "debug"]),
	render: renderWithSingletonSupport,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		const debugTab = await canvas.findByRole("tab", { name: "Debug" });
		const tabLabels = canvas.getAllByRole("tab").map((tab) => tab.textContent);
		expect(tabLabels).toEqual([
			"Summary",
			"Git",
			"Debug",
			"Browser",
			"Terminal",
		]);

		await userEvent.click(debugTab);
		await waitFor(() => {
			expect(debugTab).toHaveAttribute("aria-selected", "true");
		});

		await userEvent.click(
			canvas.getByRole("button", { name: "Close Debug tab" }),
		);

		await waitFor(() => {
			expect(canvas.queryByRole("tab", { name: "Debug" })).toBeNull();
		});
		expect(canvas.getByRole("tab", { name: "Browser" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
		expect(localStorage.getItem(singletonTabsStorageKey)).toBe('["browser"]');

		await openAddPanelMenu(canvas);
		expect(
			await body.findByRole("menuitemcheckbox", { name: "Debug" }),
		).toHaveAttribute("aria-checked", "false");
	},
};

export const ReopenedSingletonPanelStaysSingle: Story = {
	beforeEach: () => seedVisibleSingletonTabs(["debug"]),
	render: renderWithSingletonSupport,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await canvas.findByRole("tab", { name: "Debug" });

		await openAddPanelMenu(canvas);
		await userEvent.click(
			await body.findByRole("menuitemcheckbox", { name: "Debug" }),
		);

		await openAddPanelMenu(canvas);
		await userEvent.click(
			await body.findByRole("menuitemcheckbox", { name: "Debug" }),
		);
		await canvas.findByRole("tab", { name: "Debug" });
	},
};

/**
 * An archived chat is read-only, so showing a singleton panel must not write
 * the per-chat entry. The archive flow clears that entry on purpose, and
 * persisting here would recreate it for a chat the user cannot change.
 */
export const DoesNotPersistSingletonTabsForArchivedChat: Story = {
	beforeEach: clearVisibleSingletonTabs,
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			chat={{ archived: true }}
			isInputDisabled
			debugLoggingEnabled
			workspace={MockWorkspace}
			workspaceAgent={mockAgentWithBrowserApp}
			desktopChatId={AGENT_ID}
		/>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await canvas.findByRole("tab", { name: "Summary" });

		await openAddPanelMenu(canvas);
		await userEvent.click(
			await body.findByRole("menuitemcheckbox", { name: "Debug" }),
		);

		const debugTab = await canvas.findByRole("tab", { name: "Debug" });
		await waitFor(() => {
			expect(debugTab).toHaveAttribute("aria-selected", "true");
		});

		expect(localStorage.getItem(singletonTabsStorageKey)).toBeNull();
	},
};

export const RestoresPersistedSingletonPanel: Story = {
	beforeEach: () => seedVisibleSingletonTabs(["desktop"]),
	render: renderWithSingletonSupport,
};

export const HidesUnsupportedSingletonPanels: Story = {
	beforeEach: () => seedVisibleSingletonTabs(["browser", "desktop", "debug"]),
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			workspace={MockWorkspace}
			workspaceAgent={MockWorkspaceAgent}
		/>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await canvas.findByRole("tab", { name: "Summary" });
		const tabLabels = canvas.getAllByRole("tab").map((tab) => tab.textContent);
		expect(tabLabels).toEqual(["Summary", "Git", "Terminal"]);

		await openAddPanelMenu(canvas);
		await body.findByText("New terminal");
		for (const label of ["Browser", "Desktop", "Debug"]) {
			expect(body.queryByRole("menuitemcheckbox", { name: label })).toBeNull();
		}

		expect(localStorage.getItem(singletonTabsStorageKey)).toBe(
			'["browser","desktop","debug"]',
		);
	},
};

/**
 * When a chat is archived, clicking a sidebar tab must not persist the
 * selection to localStorage. The archive flow clears the entry on
 * purpose so that a subsequent unarchive starts from the default tab;
 * persisting here would silently recreate the entry for any tab the
 * user clicks while viewing the read-only archived view.
 *
 * This locks down the fix for the codex P2 review comment.
 */
export const DoesNotPersistForArchivedChat: Story = {
	beforeEach: () => {
		localStorage.removeItem(sidebarTabStorageKey);
		return () => {
			localStorage.removeItem(sidebarTabStorageKey);
		};
	},
	render: () => (
		<StoryAgentChatPageView
			showSidebarPanel
			chat={{ archived: true }}
			isInputDisabled
			workspace={MockWorkspace}
			workspaceAgent={MockWorkspaceAgent}
		/>
	),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await waitFor(() => {
			const summaryTab = canvas.getByRole("tab", { name: "Summary" });
			expect(summaryTab).toHaveAttribute("aria-selected", "true");
		});

		const gitTab = canvas.getByRole("tab", { name: "Git" });
		await userEvent.click(gitTab);

		await waitFor(() => {
			expect(gitTab).toHaveAttribute("aria-selected", "true");
		});

		expect(localStorage.getItem(sidebarTabStorageKey)).toBeNull();
	},
};

export const ArchivedWithSharing: Story = {
	render: () => (
		<StoryAgentChatPageView
			chat={{
				archived: true,
				organization_id: MockDefaultOrganization.id,
			}}
			isInputDisabled
		/>
	),
	parameters: {
		queries: [
			{
				key: preferenceSettingsKey,
				data: MockUserPreferenceSettings,
			},
			{
				key: userCompactionThresholdsKey,
				data: MockUserChatCompactionThresholds,
			},
			{
				key: getAuthorizationKey({
					checks: {
						canShareChat: {
							object: {
								resource_type: "chat",
								owner_id: MockUserOwner.id,
								organization_id: MockDefaultOrganization.id,
							},
							action: "share",
						},
					},
				}),
				data: { canShareChat: true },
			},
		],
	},
	beforeEach: () => {
		spyOn(API, "checkAuthorization").mockResolvedValue({
			canShareChat: true,
		});
		spyOn(API.experimental, "getChatACL").mockResolvedValue({
			users: [],
			groups: [],
		});
		spyOn(API.experimental, "updateChatACL").mockResolvedValue(undefined);
		spyOn(API, "getOrganizationPaginatedMembers").mockResolvedValue({
			members: [MockOrganizationMember, MockOrganizationMember2],
			count: 2,
		});
		spyOn(API, "getGroupsByOrganization").mockResolvedValue([MockGroup]);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByLabelText("Share chat"));
		const body = within(document.body);
		await body.findByText("Chat sharing");
		await body.findByText("No shared members or groups yet");
	},
};

export const ShareChatPopoverFromTopBar: Story = {
	render: () => (
		<StoryAgentChatPageView
			chat={{ organization_id: MockDefaultOrganization.id }}
		/>
	),
	parameters: {
		queries: [
			{
				key: preferenceSettingsKey,
				data: MockUserPreferenceSettings,
			},
			{
				key: userCompactionThresholdsKey,
				data: MockUserChatCompactionThresholds,
			},
			{
				key: getAuthorizationKey({
					checks: {
						canShareChat: {
							object: {
								resource_type: "chat",
								owner_id: MockUserOwner.id,
								organization_id: MockDefaultOrganization.id,
							},
							action: "share",
						},
					},
				}),
				data: { canShareChat: true },
			},
		],
	},
	beforeEach: () => {
		spyOn(API, "checkAuthorization").mockResolvedValue({
			canShareChat: true,
		});
		spyOn(API.experimental, "getChatACL").mockResolvedValue({
			users: [],
			groups: [],
		});
		spyOn(API.experimental, "updateChatACL").mockResolvedValue(undefined);
		spyOn(API, "getOrganizationPaginatedMembers").mockResolvedValue({
			members: [MockOrganizationMember, MockOrganizationMember2],
			count: 2,
		});
		spyOn(API, "getGroupsByOrganization").mockResolvedValue([MockGroup]);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByLabelText("Share chat"));
		const body = within(document.body);
		await body.findByText("Chat sharing");
		await body.findByText("No shared members or groups yet");
	},
};
