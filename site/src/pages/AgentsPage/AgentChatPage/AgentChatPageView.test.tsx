import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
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
	viewport,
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

const buildStoreWithMessages = (messages: TypesGen.ChatMessage[]) => {
	const store = createChatStore();
	store.upsertDurableMessages(messages);
	store.applyServerChatStatus("waiting");
	return store;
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

	it("keeps viewport position when a streaming response completes", async () => {
		const messages = buildLongConversation(AGENT_ID, 42);
		const store = buildStoreWithMessages(messages.slice(0, 40));
		renderView(<AgentChatPageView {...buildViewProps({ store })} />);
		await screen.findByRole("region", { name: "Messages" });
		expect(await visibleRowsAfterLayout()).toContain("message:40");

		act(() => {
			store.batch(() => {
				store.upsertDurableMessages([messages[40]]);
				store.applyServerChatStatus("running");
				store.applyMessageParts([
					{ type: "text", text: "Streaming the final answer." },
				]);
			});
		});
		expect(await visibleRowsAfterLayout()).toContain("live-assistant");

		act(() => {
			store.batch(() => {
				store.upsertDurableMessages([messages[41]]);
				store.clearStreamState();
				store.applyServerChatStatus("waiting");
			});
		});
		expect(await visibleRowsAfterLayout()).toContain("message:42");
	});

	it("loads earlier pages automatically for a short transcript until history is exhausted", async () => {
		const messages = buildLongConversation(AGENT_ID, 3);
		const store = buildStoreWithMessages(messages.slice(2));
		const first = createDeferred<undefined>();
		const second = createDeferred<undefined>();
		const fetchPage = vi
			.fn<() => Promise<void>>()
			.mockReturnValueOnce(first.promise)
			.mockReturnValueOnce(second.promise);
		const UnderflowHarness: React.FC = () => {
			const [remaining, setRemaining] = useState(2);
			const [isFetching, setIsFetching] = useState(false);
			return (
				<AgentChatPageView
					{...buildViewProps({
						store,
						hasMoreMessages: remaining > 0,
						isFetchingMoreMessages: isFetching,
						onFetchMoreMessages: async () => {
							setIsFetching(true);
							await fetchPage();
							store.upsertDurableMessages([messages[remaining - 1]]);
							setRemaining(remaining - 1);
							setIsFetching(false);
						},
					})}
				/>
			);
		};
		renderView(<UnderflowHarness />);
		await waitFor(() => expect(fetchPage).toHaveBeenCalledTimes(1));
		scrollByWheel(-viewport().scrollHeight);
		await flushLayout();
		expect(fetchPage).toHaveBeenCalledTimes(1);

		await act(async () => first.resolve(undefined));
		await waitFor(() => expect(fetchPage).toHaveBeenCalledTimes(2));
		await act(async () => second.resolve(undefined));
		scrollByWheel(-viewport().scrollHeight);
		await flushLayout();
		expect(fetchPage).toHaveBeenCalledTimes(2);
	});

	it("stops automatic loading on history error and lets keyboard users retry", async () => {
		const user = userEvent.setup();
		const store = buildStoreWithMessages(buildLongConversation(AGENT_ID, 40));
		const onFetchMoreMessages = vi.fn();
		renderView(
			<AgentChatPageView
				{...buildViewProps({
					store,
					hasMoreMessages: true,
					hasFetchMoreError: true,
					onFetchMoreMessages,
				})}
			/>,
		);
		const retry = await screen.findByRole("button", {
			name: "Retry loading earlier messages",
		});
		await flushLayout();
		scrollByWheel(-viewport().scrollHeight);
		expect((await visibleRowsAfterLayout())[0]).toBe("message:1");
		expect(onFetchMoreMessages).not.toHaveBeenCalled();

		retry.focus();
		await user.keyboard("{Enter}");
		expect(onFetchMoreMessages).toHaveBeenCalledTimes(1);
	});
});
