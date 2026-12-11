import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { Outlet } from "react-router";
import {
	afterEach,
	beforeAll,
	beforeEach,
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import type { ChatMessagePart } from "#/api/typesGenerated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { MockChat } from "#/testHelpers/chatEntities";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockUserChatCompactionThresholds,
	MockUserPreferenceSettings,
} from "#/testHelpers/entities";
import {
	flushLayout,
	setupMessageScrollerLayout,
	viewport,
} from "#/testHelpers/messageScrollerLayout";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { MessageScroller } from "#/vendor/message-scroller";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { createChatStore } from "../components/ChatConversation/chatStore";
import { buildLongConversation } from "../components/ChatConversation/storyFixtures";
import type { EditingTarget } from "../components/ChatConversation/types";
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
		editingTarget: null as EditingTarget | null,
		editingFileBlocks: [] as readonly ChatMessagePart[],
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
						{element}
					</MessageScroller.Provider>
				),
			},
		],
	});

const scrollTo = (element: HTMLElement, scrollTop: number) => {
	element.scrollTop = scrollTop;
	fireEvent.scroll(element);
};

describe("AgentChatPageView scrolling and pagination", () => {
	setupMessageScrollerLayout({ rowHeight: () => 80 });

	beforeAll(() => {
		Object.defineProperty(Range.prototype, "getBoundingClientRect", {
			configurable: true,
			value: () => new DOMRect(0, 0, 1, 16),
		});
	});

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
		expect(scrollerViewport.scrollHeight).toBeGreaterThan(
			scrollerViewport.clientHeight,
		);
		expect(onFetchMoreMessages).not.toHaveBeenCalled();

		const marker = screen.getByTestId("chat-message-message:2");
		fireEvent.wheel(scrollerViewport, { deltaY: -100 });
		scrollTo(scrollerViewport, 0);
		await flushLayout();

		await waitFor(() => {
			expect(onFetchMoreMessages).toHaveBeenCalledTimes(1);
		});

		const markerOffset =
			marker.getBoundingClientRect().top -
			scrollerViewport.getBoundingClientRect().top;

		gate.resolve(undefined);
		await screen.findByTestId("chat-message-message:1");
		await flushLayout();

		expect(
			Math.abs(
				marker.getBoundingClientRect().top -
					scrollerViewport.getBoundingClientRect().top -
					markerOffset,
			),
		).toBeLessThan(4);
	});

	it("keeps viewport position when a streaming response completes", async () => {
		const store = buildStoreWithMessages(buildLongConversation(AGENT_ID, 40));

		renderView(<AgentChatPageView {...buildViewProps({ store })} />);

		const scrollerViewport = await screen.findByRole("region", {
			name: "Messages",
		});
		await flushLayout();
		scrollTo(scrollerViewport, scrollerViewport.scrollHeight);
		await flushLayout();

		const oldest = screen.getByTestId("chat-message-message:1");
		const oldestAboveViewport = () =>
			oldest.getBoundingClientRect().bottom <=
			scrollerViewport.getBoundingClientRect().top;
		expect(oldestAboveViewport()).toBe(true);

		act(() => {
			store.batch(() => {
				store.upsertDurableMessages([
					buildMessage(41, "user", "Final question."),
				]);
				store.applyServerChatStatus("running");
				store.applyMessageParts([
					{ type: "text", text: "Streaming the final answer." },
				]);
			});
		});
		await screen.findByTestId("chat-message-live-assistant");
		await flushLayout();

		act(() => {
			store.batch(() => {
				store.upsertDurableMessages([
					buildMessage(42, "assistant", "Streaming the final answer."),
				]);
				store.clearStreamState();
				store.applyServerChatStatus("waiting");
			});
		});
		await screen.findByTestId("chat-message-message:42");
		await flushLayout();

		expect(oldestAboveViewport()).toBe(true);
	});

	it("loads earlier pages automatically for a short transcript until history is exhausted", async () => {
		const onFetch = vi.fn();

		const UnderflowHarness: React.FC = () => {
			const [store] = useState(() =>
				buildStoreWithMessages([
					buildMessage(9, "assistant", "The newest loaded message."),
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
						`Loaded underflow page ${nextPage}.`,
					),
				]);
				setLoadedPages(nextPage);
				setIsFetching(false);
			};

			return (
				<div>
					<AgentChatPageView
						{...buildViewProps({
							store,
							hasMoreMessages: loadedPages < 2,
							isFetchingMoreMessages: isFetching,
							onFetchMoreMessages: async () => {
								onFetch();
								setIsFetching(true);
							},
						})}
					/>
					<button type="button" disabled={!isFetching} onClick={completePage}>
						Complete history page
					</button>
				</div>
			);
		};

		const user = userEvent.setup();
		renderView(<UnderflowHarness />);
		const completePage = await screen.findByRole("button", {
			name: "Complete history page",
		});

		await flushLayout();
		await waitFor(() => {
			expect(onFetch).toHaveBeenCalledTimes(1);
			screen.getByRole("status", { name: "Loading earlier messages" });
		});

		scrollTo(viewport(), 0);
		await flushLayout();
		expect(onFetch).toHaveBeenCalledTimes(1);

		await user.click(completePage);
		await flushLayout();
		await waitFor(() => {
			screen.getByText(/Loaded underflow page 1\./);
			expect(onFetch).toHaveBeenCalledTimes(2);
		});

		await user.click(completePage);
		await flushLayout();
		await waitFor(() => {
			screen.getByText(/Loaded underflow page 2\./);
			expect(
				screen.queryByRole("status", { name: "Loading earlier messages" }),
			).toBeNull();
		});
		expect(onFetch).toHaveBeenCalledTimes(2);
	});

	it("stops automatic loading on history error and lets keyboard users retry", async () => {
		const onFetch = vi.fn();

		const RetryHarness: React.FC = () => {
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
				<div>
					<AgentChatPageView
						{...buildViewProps({
							store,
							hasMoreMessages: true,
							isFetchingMoreMessages: isFetching,
							hasFetchMoreError: hasError,
							onFetchMoreMessages: async () => {
								onFetch();
								setHasError(false);
								setIsFetching(true);
							},
						})}
					/>
					<button type="button" disabled={!isFetching} onClick={completePage}>
						Complete retry page
					</button>
				</div>
			);
		};

		const user = userEvent.setup();
		renderView(<RetryHarness />);
		const scrollerViewport = await screen.findByRole("region", {
			name: "Messages",
		});
		const retry = screen.getByRole("button", {
			name: "Retry loading earlier messages",
		});

		scrollTo(scrollerViewport, 0);
		await flushLayout();
		expect(onFetch).not.toHaveBeenCalled();

		retry.focus();
		expect(retry).toHaveFocus();
		await user.keyboard("{Enter}");

		await waitFor(() => {
			expect(onFetch).toHaveBeenCalledTimes(1);
			screen.getByRole("status", { name: "Loading earlier messages" });
		});

		await user.click(
			screen.getByRole("button", { name: "Complete retry page" }),
		);
		await screen.findByText("Older question 3.");
	});
});
