import { act, screen, waitFor } from "@testing-library/react";
import { Outlet } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { MockChat } from "#/testHelpers/chatEntities";
import { createDeferred } from "#/testHelpers/deferred";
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
import { createChatStore } from "../components/ChatConversation/chatStore";
import { buildLongConversation } from "../components/ChatConversation/storyFixtures";
import { AgentChatPageView } from "./AgentChatPageView";

const AGENT_ID = "agent-detail-view-1";
const DEFAULT_MODEL_ID = "model-config-1";

const defaultModelOptions: ModelSelectorOption[] = [
	{
		id: DEFAULT_MODEL_ID,
		provider: "openai",
		model: "gpt-4o",
		displayName: "GPT-4o",
	},
];

const outletContext: Partial<AgentsPageOutletContext> = {
	chatErrorReasons: {},
	setChatErrorReason: vi.fn(),
	clearChatErrorReason: vi.fn(),
	onChatReady: vi.fn(),
	isSidebarCollapsed: false,
	onToggleSidebarCollapsed: vi.fn(),
	onExpandSidebar: vi.fn(),
};

const buildMessage = (
	id: number,
	role: TypesGen.ChatMessageRole,
	text: string,
): TypesGen.ChatMessage => ({
	id,
	chat_id: AGENT_ID,
	created_at: new Date(Date.now() - (10 - id) * 60_000).toISOString(),
	role,
	content: [{ type: "text", text }],
});

const buildStoreWithMessages = (
	messages: TypesGen.ChatMessage[],
	status: TypesGen.ChatStatus = "waiting",
) => {
	const store = createChatStore();
	store.upsertDurableMessages(messages);
	store.applyServerChatStatus(status);
	return store;
};

const prependOlderMessages = (
	store: ReturnType<typeof createChatStore>,
	count: number,
) => {
	const snapshot = store.getSnapshot();
	const oldestID = snapshot.orderedMessageIDs[0] ?? 1;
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

const buildViewProps = (
	overrides: Partial<React.ComponentProps<typeof AgentChatPageView>> & {
		store: ReturnType<typeof createChatStore>;
	},
): React.ComponentProps<typeof AgentChatPageView> => ({
	chat: {
		...MockChat,
		id: AGENT_ID,
		title: "Help me refactor",
		last_model_config_id: DEFAULT_MODEL_ID,
	},
	persistedError: undefined,
	editing: {
		chatInputRef: { current: null },
		editorInitialValue: "",
		initialEditorState: undefined,
		remountKey: 0,
		editingTarget: null,
		editingFileBlocks: [],
		handleBeginHistoryEdit: vi.fn(),
		handleCancelEdit: vi.fn(),
		handleSendFromInput: vi.fn(),
		handleContentChange: vi.fn(),
	},
	effectiveSelectedModel: DEFAULT_MODEL_ID,
	setSelectedModel: vi.fn(),
	modelOptions: defaultModelOptions,
	modelCatalog: undefined,
	modelSelectorPlaceholder: "Select a model",
	hasModelOptions: true,
	isInputDisabled: false,
	isSubmissionPending: false,
	isInterruptPending: false,
	showSidebarPanel: false,
	onSetShowSidebarPanel: vi.fn(),
	debugLoggingEnabled: false,
	openPreviewEnabled: false,
	gitWatcher: {
		repositories: new Map(),
		everDirty: new Set(),
		hasReceivedChanges: true,
		refresh: vi.fn().mockReturnValue(true),
	},
	handleInterrupt: vi.fn(),
	handleDeleteQueuedMessage: vi.fn(),
	handlePromoteQueuedMessage: vi.fn(),
	handleEditQueuedMessage: vi.fn(),
	handleEndQueuedMessageEdit: vi.fn(),
	queuedMessageUnderEditID: null,
	hasMoreMessages: false,
	isFetchingMoreMessages: false,
	hasFetchMoreError: false,
	onFetchMoreMessages: vi.fn(async () => {}),
	mcpServers: [],
	selectedMCPServerIds: [],
	onMCPSelectionChange: vi.fn(),
	canConfigureAgentSetup: true,
	providerCount: 1,
	modelCount: 1,
	unsupportedProviderNames: [],
	onReasoningEffortChange: vi.fn(),
	isModelCatalogLoading: false,
	onPlanModeToggle: vi.fn(),
	isWorkspaceLoading: false,
	onImplementPlan: vi.fn(),
	onSendAskUserQuestionResponse: vi.fn(),
	urlTransform: (url: string) => url,
	...overrides,
});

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

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("loads earlier messages when reaching the start and preserves anchor position", async () => {
		const store = buildStoreWithMessages(
			buildLongConversation(AGENT_ID, 40).slice(1),
		);
		const gate = createDeferred<undefined>();
		const onFetchMoreMessages = vi.fn(async () => {
			await gate.promise;
			act(() => {
				prependOlderMessages(store, 10);
			});
		});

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
		expect(reading.length).toBeGreaterThan(0);

		gate.resolve(undefined);
		await screen.findByTestId("chat-message-message:1");
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});
});
