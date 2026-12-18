import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { defaultScheduler, notifyManager } from "react-query";
import { Outlet } from "react-router";
import {
	afterEach,
	beforeAll,
	describe,
	expect,
	it,
	onTestFinished,
	vi,
} from "vitest";
import * as apiModule from "#/api/api";
import { API } from "#/api/api";
import { chatProjectSkillsKey } from "#/api/queries/chatProjectSkills";
import { chatEntityKey, chatStoreKey } from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import type { Chat } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import {
	MockChat,
	MockChatAttachment,
	MockChatCompactionMessage,
	MockChatDiffStatus,
	MockChatMessage,
	MockChatQueuedMessage,
	MockOpenPreviewResult,
	MockPreviewAddressResponse,
	MockPreviewSignInResponse,
} from "#/testHelpers/chatEntities";
import {
	MockChatModel,
	MockChatModelProviderDescriptor,
	MockChatReasoningModelCatalog,
	MockChatRecoveryModelCatalog,
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockUserMember,
	MockUserPreferenceSettings,
	MockWorkspace,
	MockWorkspaceAgent,
	mockApiError,
	mockAxiosError,
} from "#/testHelpers/entities";
import {
	flushLayout,
	latestPromptJump,
	scrollByWheel,
	setupMessageScrollerLayout,
} from "#/testHelpers/messageScrollerLayout";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { MockResizeObserver } from "#/testHelpers/resizeObserver";
import { server } from "#/testHelpers/server";
import { MockSkill } from "#/testHelpers/skills";
import { mockWebSocketServer } from "#/testHelpers/websocketServer";
import {
	createMockWebSocket,
	type MockWebSocketServer,
} from "#/testHelpers/websockets";
import { belowLgViewportMediaQuery } from "#/utils/mobile";
import { OneWayWebSocket } from "#/utils/OneWayWebSocket";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import {
	type ChatStore,
	selectShownError,
} from "../components/ChatConversation/chatStore";
import {
	buildLongConversation,
	MockCollapsedStepsPreferences,
	MockWorkingMessages,
} from "../components/ChatConversation/storyFixtures";
import { RIGHT_PANEL_OPEN_KEY } from "../components/RightPanel/RightPanel";
import { parseStoredDraft } from "../utils/draftStorage";
import {
	getPersistedDefaultTerminalHidden,
	getPersistedDefaultTerminalReconnectionToken,
	getPersistedRightPanelTabs,
	savePersistedDefaultTerminalHidden,
	savePersistedRightPanelTabs,
} from "../utils/rightPanelTabStorage";
import type { NewPreviewTab, UserRightPanelTab } from "../utils/rightPanelTabs";
import {
	getPersistedSidebarTabId,
	savePersistedSidebarTabId,
} from "../utils/sidebarTabStorage";
import AgentChatPage from "./AgentChatPage";

const mockProjectChat = { ...MockChat, project_id: "project-1" };
const mockPullRequestChat = {
	...MockChat,
	diff_statuses: [MockChatDiffStatus],
};

const outletContext = {
	chatErrorReasons: {},
	setChatErrorReason: vi.fn(),
	clearChatErrorReason: vi.fn(),
	onChatReady: vi.fn(),
} satisfies Partial<AgentsPageOutletContext>;

const mockChatStream = (chat: Chat) => {
	let server: MockWebSocketServer | undefined;
	vi.spyOn(apiModule, "watchChat").mockImplementation(
		() =>
			new OneWayWebSocket({
				apiRoute: `/api/experimental/chats/${chat.id}/stream`,
				websocketInit: (url, protocol) => {
					const [socket, socketServer] = createMockWebSocket(url, protocol);
					server = socketServer;
					return socket;
				},
			}),
	);
	// Deliver all frames before React commits the first frame's updates.
	return (
		...frames: (TypesGen.ChatStreamEvent | TypesGen.ChatStreamEvent[])[]
	) =>
		act(() => {
			for (const frame of frames) {
				const data = JSON.stringify(Array.isArray(frame) ? frame : [frame]);
				server?.publishMessage(new MessageEvent("message", { data }));
			}
		});
};

const mockChatPageApi = (
	chat: Chat,
	queuedMessages: readonly TypesGen.ChatQueuedMessage[] = [],
) => {
	const publish = mockChatStream(chat);
	vi.spyOn(API.experimental, "getChat").mockResolvedValue(chat);
	vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
		messages: [],
		queued_messages: [...queuedMessages],
		has_more: false,
		snapshot_version: 1,
	});
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: [
			{
				...MockChatModel,
				id: chat.last_model_config_id,
				organization_id: chat.organization_id,
				is_default: true,
			},
		],
		providers: [MockChatModelProviderDescriptor],
		unsupported_providers: [],
	});
	vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
		MockUserPreferenceSettings,
	);
	vi.spyOn(API, "checkAuthorization").mockImplementation(async ({ checks }) =>
		Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
	);
	vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([]);
	return publish;
};

/** The transcript has messages before the loaded page. */
const mockOlderMessages = () =>
	vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
		messages: [MockChatMessage],
		queued_messages: [],
		has_more: true,
	});

const renderChatPage = (chat: Chat) =>
	renderWithAuth(<Outlet context={outletContext} />, {
		path: "/agents",
		route: `/agents/${chat.id}`,
		children: [{ path: ":agentId", element: <AgentChatPage /> }],
	});

/**
 * Waits for the loaded chat. The loading view renders its own overview toggle
 * and a skeleton card with the same names, and unmounts them when the chat
 * loads.
 */
const waitForLoadedChat = () =>
	screen.findByRole("region", { name: "Messages" });

/**
 * jsdom has no layout, so the chat measures 0px wide and shows the overview
 * card on top of the transcript. A wide chat docks the card beside it.
 */
const mockWideChat = () =>
	vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(1920);

const findOverviewToggle = ({ expanded }: { expanded: boolean }) =>
	screen.findByRole("button", { name: "Toggle overview", expanded });

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	localStorage.clear();
});

beforeAll(() => {
	// Lexical measures the selection to scroll it into view; jsdom has no
	// layout.
	Object.defineProperty(Range.prototype, "getBoundingClientRect", {
		configurable: true,
		value: () => new DOMRect(0, 0, 1, 16),
	});
});

// Renders the page for MockChat with the given queued rows; the user owns
// the chat. publish delivers stream events to the page. Queries are scoped
// to this render, so a test can render the page twice as two tabs.
const renderQueuedChat = ({
	queuedMessages,
	messages = [],
	chat = MockChat,
	models = [{ ...MockChatModel, id: chat.last_model_config_id }],
}: {
	queuedMessages: readonly TypesGen.ChatQueuedMessage[];
	messages?: readonly TypesGen.ChatMessage[];
	chat?: TypesGen.Chat;
	models?: readonly TypesGen.ChatModel[];
}) => {
	const publish = mockChatStream(chat);
	vi.spyOn(API.experimental, "getChat").mockResolvedValue(chat);
	vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
		messages,
		queued_messages: [...queuedMessages],
		has_more: false,
		snapshot_version: 1,
	});
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue({
		models: models.map((model) => ({
			...model,
			organization_id: chat.organization_id,
		})),
		providers: [MockChatModelProviderDescriptor],
		unsupported_providers: [],
	});
	vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
		MockUserPreferenceSettings,
	);
	vi.spyOn(API, "checkAuthorization").mockImplementation(async ({ checks }) =>
		Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
	);
	vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([]);
	const editChatQueuedMessage = vi
		.spyOn(API.experimental, "editChatQueuedMessage")
		.mockResolvedValue(undefined);
	const deleteChatQueuedMessage = vi
		.spyOn(API.experimental, "deleteChatQueuedMessage")
		.mockResolvedValue(undefined);
	const promoteChatQueuedMessage = vi
		.spyOn(API.experimental, "promoteChatQueuedMessage")
		.mockResolvedValue(undefined);
	const user = userEvent.setup();

	const { container, queryClient, unmount } = renderWithAuth(
		<Outlet context={outletContext} />,
		{
			path: "/agents",
			route: `/agents/${chat.id}`,
			children: [{ path: ":agentId", element: <AgentChatPage /> }],
		},
	);
	const view = within(container);

	const composer = () => view.getByRole("textbox", { name: "Chat message" });
	// Lexical does not handle userEvent keystrokes in jsdom; a paste goes
	// through its input path.
	const type = async (text: string) => {
		await user.click(
			await view.findByRole("textbox", { name: "Chat message" }),
		);
		await user.paste(text);
	};
	// The tests render one queued row, so its actions have unique names.
	const rowAction = async (action: string) => {
		await user.click(await view.findByRole("button", { name: action }));
	};

	return {
		user,
		view,
		queryClient,
		unmount,
		composer,
		type,
		rowAction,
		publish,
		editChatQueuedMessage,
		deleteChatQueuedMessage,
		promoteChatQueuedMessage,
	};
};

describe("AgentChatPage", () => {
	describe("sending from history", () => {
		setupMessageScrollerLayout({ rowHeight: () => 100 });

		const expectAtEnd = (viewport: HTMLElement) => {
			const settled = viewport.scrollTop;
			scrollByWheel(500);
			expect(viewport.scrollTop).toBe(settled);
		};

		it("scrolls once at submit and not again when the stream confirms the prompt", async () => {
			const page = renderQueuedChat({
				messages: buildLongConversation(MockChat.id, 8),
				queuedMessages: [],
			});
			const send = createDeferred<TypesGen.CreateChatMessageResponse>();
			const createMessage = vi
				.spyOn(API.experimental, "createChatMessage")
				.mockReturnValue(send.promise);
			const viewport = await waitForLoadedChat();
			await page.type("Follow-up question.");
			await flushLayout();
			viewport.scrollTop = 0;
			fireEvent.scroll(viewport);
			const scrollTo = vi.mocked(Element.prototype.scrollTo);
			scrollTo.mockClear();

			await page.user.keyboard("{Enter}");
			await waitFor(() => expect(createMessage).toHaveBeenCalledTimes(1));
			await flushLayout();
			expect(scrollTo.mock.calls).toEqual([
				[expect.objectContaining({ behavior: "auto" })],
			]);

			const mockConfirmedMessage: TypesGen.ChatMessage = {
				...MockChatMessage,
				id: 9,
				content: [{ type: "text", text: "Follow-up question." }],
			};
			await page.publish({
				type: "message",
				chat_id: MockChat.id,
				snapshot_version: 2,
				message: mockConfirmedMessage,
			});
			await page.publish({
				type: "status",
				chat_id: MockChat.id,
				status: { status: "running" },
			});
			const store = page.queryClient.getQueryData<ChatStore>(
				chatStoreKey(MockChat.id),
			);
			await waitFor(() =>
				expect(store?.getSnapshot().orderedMessageIDs.at(-1)).toBe(9),
			);
			await flushLayout();
			expect(scrollTo).toHaveBeenCalledTimes(1);

			await page.publish({
				type: "message",
				chat_id: MockChat.id,
				snapshot_version: 3,
				message: { ...MockChatMessage, id: 10 },
			});
			await flushLayout();
			const newerPrompt = viewport.scrollTop;
			send.resolve({ queued: false, message: mockConfirmedMessage });
			await flushLayout();
			expect(viewport.scrollTop).toBe(newerPrompt);
		});

		const sendDuringTurn = async ({
			lane = "steer",
			from = "history",
			withWorkingBlock = false,
		}: {
			withWorkingBlock?: boolean;
			lane?: TypesGen.ChatBusyBehavior;
			from?: "history" | "live" | "start";
		} = {}) => {
			const page = renderQueuedChat({
				chat: { ...MockChat, status: "running" },
				messages: withWorkingBlock
					? [
							...MockWorkingMessages,
							...buildLongConversation(MockChat.id, 12).slice(6),
						]
					: buildLongConversation(MockChat.id, 12).slice(2),
				queuedMessages: [],
			});
			if (withWorkingBlock) {
				vi.mocked(API.getUserPreferenceSettings).mockResolvedValue(
					MockCollapsedStepsPreferences,
				);
			}
			const send = createDeferred<TypesGen.CreateChatMessageResponse>();
			const createMessage = vi
				.spyOn(API.experimental, "createChatMessage")
				.mockReturnValue(send.promise);
			const viewport = await waitForLoadedChat();
			await page.publish({
				type: "status",
				chat_id: MockChat.id,
				status: { status: "running" },
			});
			await act(() => page.type("Use the other file."));
			await flushLayout();
			if (from !== "live") {
				scrollByWheel(from === "start" ? -1000 : -400);
			}
			const reading = viewport.scrollTop;
			await act(() =>
				page.user.keyboard(
					lane === "queue" ? "{Control>}{Enter}{/Control}" : "{Enter}",
				),
			);
			await waitFor(() => expect(createMessage).toHaveBeenCalledTimes(1));

			const mockQueuedMessage: TypesGen.ChatQueuedMessage = {
				...MockChatQueuedMessage,
				busy_behavior: lane,
				content: [{ type: "text", text: "Use the other file." }],
			};
			const acknowledge = (
				response: TypesGen.CreateChatMessageResponse = {
					queued: true,
					queued_message: mockQueuedMessage,
				},
			) =>
				act(async () => {
					send.resolve(response);
					await send.promise;
				});
			const mockMessage = {
				...MockChatMessage,
				id: 13,
				content: mockQueuedMessage.content,
				queued_message_id: mockQueuedMessage.id,
			};
			const deliver = async (...messages: TypesGen.ChatMessage[]) => {
				await page.publish(
					messages.map(
						(message): TypesGen.ChatStreamEvent => ({
							type: "message",
							chat_id: MockChat.id,
							snapshot_version: message.id,
							message,
						}),
					),
				);
				await flushLayout();
			};
			const updateQueue = (...queued_messages: TypesGen.ChatQueuedMessage[]) =>
				page.publish({
					type: "queue_update",
					chat_id: MockChat.id,
					queued_messages,
				});
			return {
				...page,
				mockQueuedMessage,
				updateQueue,
				viewport,
				reading,
				reject: send.reject,
				acknowledge,
				deliver,
				mockMessage,
			};
		};

		it.each(["response", "stream"])(
			"pins only this tab's correction when the %s arrives first",
			async (first) => {
				const { viewport, reading, acknowledge, deliver, mockMessage } =
					await sendDuringTurn();
				if (first === "response") {
					await acknowledge();
				}
				// Another tab sent the same text, but its queue ID differs.
				await deliver({
					...mockMessage,
					queued_message_id: mockMessage.queued_message_id + 1,
				});
				expect(viewport.scrollTop).toBe(reading);
				await deliver({ ...mockMessage, id: 14 });
				if (first === "stream") {
					await acknowledge();
					await flushLayout();
				}
				expect(viewport.scrollTop).toBeGreaterThan(reading);
				expectAtEnd(viewport);
			},
		);

		it.each([
			["history", "response", "running"],
			["history", "stream", "running"],
			["live", "response", "running"],
			["live", "stream", "running"],
			["live", "response", "completed"],
			["live", "stream", "completed"],
			["live", "response", "local only"],
			["live", "stream", "local only"],
		] as const)(
			"pins the local correction unless following a newer turn in the same batch (%s, %s first, %s)",
			async (from, first, batch) => {
				const page = await sendDuringTurn({ from });
				if (first === "response") {
					await page.acknowledge();
				}
				if (batch !== "running") {
					await page.publish({
						type: "status",
						chat_id: MockChat.id,
						status: { status: "waiting" },
					});
				}
				const [mockReply, mockNextPrompt, mockAnswer] = buildLongConversation(
					MockChat.id,
					16,
				).slice(13);
				await page.deliver(
					page.mockMessage,
					mockReply,
					batch === "local only" ? { ...mockReply, id: 15 } : mockNextPrompt,
					mockAnswer,
				);
				if (first === "stream") {
					await page.acknowledge();
					await flushLayout();
				}
				const pinned = page.viewport.scrollTop;
				expect(pinned).toBeGreaterThan(page.reading);
				if (from === "live" && batch !== "local only") {
					expectAtEnd(page.viewport);
				} else {
					// Only the local prompt leaves more of the batch below the viewport.
					scrollByWheel(500);
					expect(page.viewport.scrollTop).toBeGreaterThan(pinned);
				}
			},
		);

		it("follows the latest turn after Scroll to bottom supersedes a correction", async () => {
			const { user, viewport, acknowledge, deliver, mockMessage } =
				await sendDuringTurn();
			await user.click(
				screen.getByRole("button", { name: "Scroll to bottom" }),
			);
			await deliver(
				mockMessage,
				...buildLongConversation(MockChat.id, 16).slice(13),
			);
			await acknowledge();
			await flushLayout();
			expectAtEnd(viewport);
		});

		it("pins only the newest of two corrections awaiting delivery", async () => {
			const page = await sendDuringTurn();
			await page.acknowledge();
			await page.updateQueue(page.mockQueuedMessage);
			const mockNewerQueuedMessage = { ...page.mockQueuedMessage, id: 2 };
			vi.mocked(API.experimental.createChatMessage).mockResolvedValueOnce({
				queued: true,
				queued_message: mockNewerQueuedMessage,
			});
			await page.type("Use the other file.");
			await page.user.keyboard("{Enter}");
			await waitFor(() =>
				expect(API.experimental.createChatMessage).toHaveBeenCalledTimes(2),
			);
			await page.deliver(page.mockMessage);
			expect(page.viewport.scrollTop).toBe(page.reading);
			await page.deliver({
				...page.mockMessage,
				id: 14,
				queued_message_id: mockNewerQueuedMessage.id,
			});
			expect(page.viewport.scrollTop).toBeGreaterThan(page.reading);
		});

		it.each(["before", "after"])(
			"does not repin a correction acknowledged %s the next turn starts",
			async (timing) => {
				const { viewport, deliver, acknowledge, mockMessage } =
					await sendDuringTurn({ from: "live" });
				await deliver(mockMessage);
				const mockReply: TypesGen.ChatMessage = {
					...MockChatMessage,
					role: "assistant",
				};
				for (const id of [14, 15, 16]) {
					await deliver({ ...mockReply, id });
				}
				if (timing === "before") {
					const reading = viewport.scrollTop;
					await acknowledge();
					await flushLayout();
					expect(viewport.scrollTop).toBe(reading);
				}
				await deliver({ ...MockChatMessage, id: 17 });
				const next = viewport.scrollTop;
				if (timing === "after") {
					await acknowledge();
					await flushLayout();
					expect(viewport.scrollTop).toBe(next);
				}
				await deliver({ ...mockReply, id: 18 });
				expect(viewport.scrollTop).toBe(next);
			},
		);

		it.each(["with", "before"])(
			"pins a correction after a horizontal pan when history loads %s delivery",
			async (timing) => {
				const { viewport, acknowledge, deliver, mockMessage } =
					await sendDuringTurn({ from: "start" });
				await acknowledge();
				fireEvent.wheel(viewport, { deltaX: 100, deltaY: 1 });
				const earlier = buildLongConversation(MockChat.id, 2);
				if (timing === "before") {
					await deliver(...earlier);
					fireEvent.scroll(viewport);
					await deliver(mockMessage);
				} else {
					await deliver(...earlier, mockMessage);
				}
				expectAtEnd(viewport);
			},
		);

		it("pins a correction delivered directly when the turn ends during submission", async () => {
			const { viewport, reading, acknowledge, deliver, mockMessage } =
				await sendDuringTurn();
			const mockDirectMessage = {
				...mockMessage,
				queued_message_id: undefined,
			};
			await acknowledge({ queued: false, message: mockDirectMessage });
			await deliver(mockDirectMessage);
			expect(viewport.scrollTop).toBeGreaterThan(reading);
			expectAtEnd(viewport);
		});

		it.each(["scrolling", "focus on Messages", "tabbing into history"])(
			"respects %s after sending a correction but before delivery",
			async (navigation) => {
				const { user, viewport, acknowledge, deliver, mockMessage } =
					await sendDuringTurn();
				if (navigation === "scrolling") {
					scrollByWheel(-200);
				} else {
					viewport.focus();
					if (navigation === "tabbing into history") {
						await user.tab();
					}
				}
				const reading = viewport.scrollTop;
				await acknowledge();
				await deliver(mockMessage);
				expect(viewport.scrollTop).toBe(reading);
			},
		);

		it.each(["jump", "toggle"])(
			"respects a %s without button focus before delivery",
			async (action) => {
				const { viewport, reading, acknowledge, deliver, mockMessage } =
					await sendDuringTurn({ withWorkingBlock: action === "toggle" });
				await acknowledge();
				// Some browsers activate a button without moving focus to it.
				if (action === "jump") {
					fireEvent.click(latestPromptJump("previous"));
					expect(viewport.scrollTop).not.toBe(reading);
				} else {
					fireEvent.click(
						within(viewport).getByRole("button", { name: /^Worked for/ }),
					);
				}
				await flushLayout();
				const position = viewport.scrollTop;
				await deliver(mockMessage);
				expect(viewport.scrollTop).toBe(position);
			},
		);

		it("catches up after focus leaves the transcript unless the reader scrolled away", async () => {
			const { viewport, reading, deliver, acknowledge, composer, mockMessage } =
				await sendDuringTurn({ from: "live" });
			latestPromptJump("previous").focus();
			await acknowledge();
			await deliver(mockMessage);
			expect(viewport.scrollTop).toBe(reading);
			composer().focus();
			await flushLayout();
			expectAtEnd(viewport);
			latestPromptJump("previous").focus();
			scrollByWheel(-300);
			const history = viewport.scrollTop;
			composer().focus();
			await deliver({ ...MockChatMessage, id: 14 });
			expect(viewport.scrollTop).toBe(history);
		});

		it("keeps following after a deleted correction and a focus round trip", async () => {
			const page = await sendDuringTurn({ from: "live" });
			await page.acknowledge();
			await page.updateQueue(page.mockQueuedMessage);
			await page.rowAction("Remove from queue");
			await page.updateQueue();
			latestPromptJump("previous").focus();
			page.composer().focus();
			await page.deliver({ ...MockChatMessage, id: 13, role: "assistant" });
			expectAtEnd(page.viewport);
		});

		it("keeps following when focus returns to the composer after a rejected correction", async () => {
			const { viewport, reject, deliver, composer } = await sendDuringTurn({
				from: "live",
			});
			reject(mockApiError({ message: "Correction rejected." }));
			await within(viewport).findByText("Correction rejected.");
			await flushLayout();
			latestPromptJump("previous").focus();
			composer().focus();
			const reading = viewport.scrollTop;
			await deliver({ ...MockChatMessage, id: 13 });
			expect(viewport.scrollTop).toBeGreaterThan(reading);
			expectAtEnd(viewport);
		});

		it.each(["Send now", "empty Enter"])(
			"pins a queued prompt promoted with %s",
			async (action) => {
				const page = await sendDuringTurn({ lane: "queue" });
				await page.acknowledge();
				await page.updateQueue(page.mockQueuedMessage);
				const promote = createDeferred<undefined>();
				page.promoteChatQueuedMessage.mockReturnValueOnce(promote.promise);
				if (action === "Send now") {
					await page.rowAction(action);
					promote.resolve(undefined);
				} else {
					await page.user.keyboard("{Enter}");
				}
				await waitFor(() =>
					expect(page.promoteChatQueuedMessage).toHaveBeenCalledWith(
						MockChat.id,
						page.mockQueuedMessage.id,
					),
				);
				await page.updateQueue();
				await page.deliver(page.mockMessage);
				if (action === "empty Enter") {
					expect(page.viewport.scrollTop).toBe(page.reading);
					promote.resolve(undefined);
					await flushLayout();
				}
				expect(page.viewport.scrollTop).toBeGreaterThan(page.reading);
				expectAtEnd(page.viewport);
			},
		);

		it("keeps the reader in history when a message queued for after the turn arrives", async () => {
			const { viewport, reading, acknowledge, deliver, mockMessage } =
				await sendDuringTurn({ lane: "queue" });
			await acknowledge();
			await deliver(mockMessage);
			expect(viewport.scrollTop).toBe(reading);
		});

		it("keeps the reader in history until they choose to view the send error", async () => {
			const page = renderQueuedChat({
				messages: buildLongConversation(MockChat.id, 8),
				queuedMessages: [],
			});
			const send = createDeferred<TypesGen.CreateChatMessageResponse>();
			vi.spyOn(API.experimental, "createChatMessage").mockReturnValue(
				send.promise,
			);
			const viewport = await waitForLoadedChat();
			await page.type("Follow-up question.");
			await page.user.keyboard("{Enter}");
			await within(viewport).findByText("Follow-up question.");
			await flushLayout();
			scrollByWheel(-500);
			await flushLayout();
			const reading = viewport.scrollTop;

			send.reject(mockApiError({ message: "Message rejected." }));
			await within(viewport).findByText("Message rejected.");
			await flushLayout();
			expect(viewport.scrollTop).toBe(reading);

			await page.user.click(
				page.view.getByRole("button", { name: "View error" }),
			);
			expect(viewport.scrollTop).toBeGreaterThan(reading);
			expectAtEnd(viewport);
		});

		it.each(["wheel", "Next"])(
			"follows restored history after returning to the pending edit with %s",
			async (method) => {
				const page = renderQueuedChat({
					messages: buildLongConversation(MockChat.id, 12),
					queuedMessages: [],
				});
				const edit = createDeferred<TypesGen.EditChatMessageResponse>();
				const editMessage = vi
					.spyOn(API.experimental, "editChatMessage")
					.mockReturnValue(edit.promise);
				const viewport = await waitForLoadedChat();
				const edits = await page.view.findAllByRole("button", {
					name: "Edit message",
				});
				await page.user.click(edits[2]);
				await page.user.click(
					await page.view.findByRole("button", { name: "Save edit" }),
				);
				await waitFor(() => expect(editMessage).toHaveBeenCalledTimes(1));
				await flushLayout();
				const pinned = viewport.scrollTop;
				await page.user.click(latestPromptJump("previous"));
				await flushLayout();
				expect(viewport.scrollTop).toBeLessThan(pinned);
				if (method === "wheel") {
					scrollByWheel(800);
				} else {
					await page.user.click(latestPromptJump("next"));
				}
				await flushLayout();
				expect(viewport.scrollTop).toBeGreaterThanOrEqual(pinned);

				edit.reject(mockApiError({ message: "Edit rejected." }));
				await within(viewport).findByText("Edit rejected.");
				await flushLayout();
				expect(viewport.scrollTop).toBeGreaterThan(pinned);
				expectAtEnd(viewport);
			},
		);
	});

	const mockRunningChat: Chat = { ...MockChat, status: "running" };

	const compactNow = async (page: ReturnType<typeof renderQueuedChat>) => {
		await page.user.click(
			screen.getByRole("button", { name: /context usage/i }),
		);
		await page.user.click(screen.getByRole("button", { name: "Compact now" }));
	};

	it("compacts without sending or discarding the draft and its attachment", async () => {
		const response = createDeferred<Chat>();
		const compact = vi
			.spyOn(API.experimental, "compactChat")
			.mockReturnValue(response.promise);
		const send = vi
			.spyOn(API.experimental, "createChatMessage")
			.mockResolvedValue({ queued: false });
		vi.spyOn(API.experimental, "uploadChatFile").mockResolvedValue({
			id: "file-1",
		});
		const page = renderQueuedChat({
			messages: MockWorkingMessages,
			queuedMessages: [],
		});
		await waitForLoadedChat();
		await page.publish({
			type: "status",
			chat_id: MockChat.id,
			status: { status: "waiting" },
		});
		await page.type("Keep this draft");
		await page.user.upload(
			screen.getByTestId("chat-attachment-file-input"),
			new File(["png"], "shot.png", { type: "image/png" }),
		);
		await compactNow(page);
		await waitFor(() =>
			expect(compact).toHaveBeenCalledExactlyOnceWith(MockChat.id),
		);
		await compactNow(page);
		expect(compact).toHaveBeenCalledTimes(1);
		await page.user.keyboard("{Escape}");
		expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
		await page.user.click(page.composer());
		await page.user.keyboard("{Enter}");

		response.resolve(mockRunningChat);
		await waitFor(() => expect(page.queryClient.isMutating()).toBe(0));
		await page.publish(
			{
				type: "message",
				chat_id: MockChat.id,
				snapshot_version: 2,
				message: { ...MockChatCompactionMessage, id: 7 },
			},
			{ type: "status", chat_id: MockChat.id, status: { status: "waiting" } },
		);
		expect(send).not.toHaveBeenCalled();
		await compactNow(page);
		expect(compact).toHaveBeenCalledTimes(1);
		await page.user.keyboard("{Escape}");

		await page.user.click(screen.getByRole("button", { name: "Send" }));
		await waitFor(() =>
			expect(send).toHaveBeenCalledExactlyOnceWith(
				MockChat.id,
				expect.objectContaining({
					content: [
						{ type: "text", text: "Keep this draft" },
						{ type: "file", file_id: "file-1" },
					],
				}),
			),
		);
	});

	it("lets the user retry /compact without retyping it after the server rejects it", async () => {
		vi.spyOn(API.experimental, "getUserSkills").mockResolvedValue([]);
		vi.spyOn(API.experimental, "getOrganizationSkills").mockResolvedValue([]);
		const message = "Cannot compact the chat in its current state.";
		const compact = vi
			.spyOn(API.experimental, "compactChat")
			.mockRejectedValueOnce(mockAxiosError({ status: 409, message }))
			.mockResolvedValue(mockRunningChat);
		const toastError = vi.spyOn(toast, "error");
		const page = renderQueuedChat({
			chat: mockRunningChat,
			messages: MockWorkingMessages,
			queuedMessages: [],
		});
		await waitForLoadedChat();
		await page.type("/compact");
		await page.user.click(
			screen.getByRole("button", { name: "Send during turn" }),
		);
		await waitFor(() => expect(toastError).toHaveBeenCalledWith(message));
		expect(compact).toHaveBeenCalledExactlyOnceWith(MockChat.id);

		await page.publish({
			type: "status",
			chat_id: MockChat.id,
			status: { status: "waiting" },
		});
		await page.user.click(screen.getByRole("button", { name: "Send" }));
		await waitFor(() => expect(compact).toHaveBeenCalledTimes(2));
	});

	it.each([false, true])(
		"clears only the error that preceded compaction (new error: %s)",
		async (newError) => {
			const page = renderQueuedChat({
				messages: MockWorkingMessages,
				queuedMessages: newError ? [MockChatQueuedMessage] : [],
			});
			vi.spyOn(API.experimental, "createChatMessage").mockRejectedValue(
				mockApiError({ message: "Send failed." }),
			);
			const response = createDeferred<Chat>();
			const compact = vi
				.spyOn(API.experimental, "compactChat")
				.mockReturnValue(response.promise);
			await waitForLoadedChat();
			const store = page.queryClient.getQueryData<ChatStore>(
				chatStoreKey(MockChat.id),
			);
			const shownError = () => store && selectShownError(store.getSnapshot());
			await page.type("Retry this");
			await page.user.keyboard("{Enter}");
			await waitFor(() => expect(shownError()?.message).toBe("Send failed."));
			await compactNow(page);
			await waitFor(() => expect(compact).toHaveBeenCalledOnce());
			expect(shownError()?.message).toBe("Send failed.");
			if (newError) {
				page.promoteChatQueuedMessage.mockRejectedValueOnce(
					mockApiError({ message: "Promotion failed." }),
				);
				await page.rowAction("Send now");
				await waitFor(() =>
					expect(shownError()?.message).toBe("Promotion failed."),
				);
			}
			response.resolve(mockRunningChat);
			await waitFor(() => expect(page.queryClient.isMutating()).toBe(0));
			expect(shownError()?.message).toBe(
				newError ? "Promotion failed." : undefined,
			);
		},
	);

	it("blocks compaction during a turn and reports a failed recovery after it errors", async () => {
		const compact = vi
			.spyOn(API.experimental, "compactChat")
			.mockRejectedValue(mockApiError({ message: "Nothing to compact." }));
		const toastError = vi.spyOn(toast, "error");
		const page = renderQueuedChat({
			messages: MockWorkingMessages,
			queuedMessages: [],
		});
		await waitForLoadedChat();
		await page.user.click(
			screen.getByRole("button", { name: /context usage/i }),
		);
		await page.publish({
			type: "status",
			chat_id: MockChat.id,
			status: { status: "running" },
		});
		const compactButton = screen.getByRole("button", { name: "Compact now" });
		expect(compactButton.ariaDisabled).toBe("true");
		expect(compactButton).toHaveAccessibleDescription(
			"Wait until the chat is idle.",
		);
		await page.user.click(compactButton);
		expect(compact).not.toHaveBeenCalled();

		await page.publish({
			type: "error",
			chat_id: MockChat.id,
			error: { message: "Context limit exceeded.", retryable: false },
		});
		outletContext.clearChatErrorReason.mockClear();
		await page.user.click(screen.getByRole("button", { name: "Compact now" }));
		await waitFor(() =>
			expect(toastError).toHaveBeenCalledWith("Nothing to compact."),
		);
		expect(outletContext.clearChatErrorReason).not.toHaveBeenCalled();

		await compactNow(page);
		await waitFor(() => expect(compact).toHaveBeenCalledTimes(2));
	});

	it("refreshes the project actions after a send fails", async () => {
		mockChatPageApi(mockProjectChat);
		const getChatProjectSkills = vi
			.spyOn(API.experimental, "getChatProjectSkills")
			.mockResolvedValue([{ ...MockSkill, name: "deploy", action: true }]);
		const createChatMessage = vi
			.spyOn(API.experimental, "createChatMessage")
			.mockRejectedValue(
				mockApiError({ message: 'Skill "deploy" is not available.' }),
			);
		const user = userEvent.setup();

		const { queryClient } = renderChatPage(mockProjectChat);

		// The actions bar remounts after the send, so only the failure's
		// invalidation may refetch the list.
		queryClient.setQueryDefaults(
			chatProjectSkillsKey(mockProjectChat.project_id),
			{ staleTime: Number.POSITIVE_INFINITY },
		);
		await user.click(await screen.findByRole("button", { name: "deploy" }));
		// The page and the actions bar share the list, so let both settle.
		await waitFor(() =>
			expect(
				queryClient.isFetching({
					queryKey: chatProjectSkillsKey(mockProjectChat.project_id),
				}),
			).toBe(0),
		);
		const listRequestsBeforeSend = getChatProjectSkills.mock.calls.length;
		await user.click(screen.getByRole("button", { name: "Send" }));

		await waitFor(() => expect(createChatMessage).toHaveBeenCalledTimes(1));
		await waitFor(() =>
			expect(getChatProjectSkills).toHaveBeenCalledTimes(
				listRequestsBeforeSend + 1,
			),
		);
	});

	it.each(["resolves", "rejects"] as const)(
		"starts a send only after an earlier queue request %s",
		async (outcome) => {
			const page = renderQueuedChat({
				queuedMessages: [{ ...MockChatQueuedMessage, chat_id: MockChat.id }],
			});
			const deleted = createDeferred<undefined>();
			page.deleteChatQueuedMessage.mockReturnValue(deleted.promise);
			const createChatMessage = vi
				.spyOn(API.experimental, "createChatMessage")
				.mockResolvedValue({ queued: false });

			await page.rowAction("Remove from queue");
			await page.type("hello");
			await page.user.click(screen.getByRole("button", { name: "Send" }));
			await waitFor(() =>
				expect(page.deleteChatQueuedMessage).toHaveBeenCalledTimes(1),
			);
			expect(createChatMessage).not.toHaveBeenCalled();

			act(() => {
				if (outcome === "resolves") {
					deleted.resolve(undefined);
				} else {
					deleted.reject(mockApiError({ message: "Internal error." }));
				}
			});
			await waitFor(() => expect(createChatMessage).toHaveBeenCalledTimes(1));
		},
	);

	it("docks the overview card in a wide chat and saves the toggle's choice", async () => {
		mockChatPageApi(MockChat);
		mockWideChat();
		let preferences = MockUserPreferenceSettings;
		vi.spyOn(API, "getUserPreferenceSettings").mockImplementation(
			async () => preferences,
		);
		const updatePreferences = vi
			.spyOn(API, "updateUserPreferenceSettings")
			.mockImplementation(async (req) => {
				preferences = { ...preferences, ...req };
				return preferences;
			});
		const user = userEvent.setup();
		const firstPage = renderChatPage(MockChat);
		await waitForLoadedChat();

		await user.click(await findOverviewToggle({ expanded: true }));
		await findOverviewToggle({ expanded: false });
		expect(updatePreferences).toHaveBeenCalledWith({
			agent_chat_overview_open: false,
		});

		firstPage.unmount();
		renderChatPage(MockChat);
		await waitForLoadedChat();
		await findOverviewToggle({ expanded: false });
	});

	it("keeps the docked overview card's stored state when the save fails", async () => {
		mockChatPageApi(MockChat);
		mockWideChat();
		vi.spyOn(API, "updateUserPreferenceSettings").mockRejectedValue(
			mockApiError({ message: "Internal error." }),
		);
		const toastError = vi.spyOn(toast, "error");
		const user = userEvent.setup();
		renderChatPage(MockChat);
		await waitForLoadedChat();

		await user.click(await findOverviewToggle({ expanded: true }));

		await waitFor(() =>
			expect(toastError).toHaveBeenCalledWith("Internal error."),
		);
		await findOverviewToggle({ expanded: true });
	});

	it("saves quick presses of the docked overview toggle one at a time", async () => {
		mockChatPageApi(MockChat);
		mockWideChat();
		const firstSave = createDeferred<TypesGen.UserPreferenceSettings>();
		const updatePreferences = vi
			.spyOn(API, "updateUserPreferenceSettings")
			.mockReturnValueOnce(firstSave.promise)
			.mockResolvedValue(MockUserPreferenceSettings);
		const user = userEvent.setup();
		renderChatPage(MockChat);
		await waitForLoadedChat();

		await user.click(await findOverviewToggle({ expanded: true }));
		await user.click(await findOverviewToggle({ expanded: false }));
		await findOverviewToggle({ expanded: true });
		expect(updatePreferences).toHaveBeenCalledTimes(1);

		act(() =>
			firstSave.resolve({
				...MockUserPreferenceSettings,
				agent_chat_overview_open: false,
			}),
		);
		await waitFor(() =>
			expect(updatePreferences).toHaveBeenLastCalledWith({
				agent_chat_overview_open: true,
			}),
		);
	});

	it("focuses a row's panel tab and keeps the docked overview card beside a chat that still has room", async () => {
		mockChatPageApi(mockPullRequestChat);
		mockWideChat();
		const updatePreferences = vi.spyOn(API, "updateUserPreferenceSettings");
		const user = userEvent.setup();
		renderChatPage(mockPullRequestChat);
		await waitForLoadedChat();

		const card = await screen.findByRole("complementary", {
			name: "Overview",
		});
		await user.click(
			within(card).getByRole("button", { name: "1 branch", expanded: false }),
		);
		await user.click(within(card).getByRole("button", { name: /#123/ }));
		expect(screen.getByRole("tab", { name: "Git" })).toHaveFocus();
		screen.getByRole("button", { name: "Toggle panel", expanded: true });
		await findOverviewToggle({ expanded: true });
		expect(updatePreferences).not.toHaveBeenCalled();
	});

	it("hides the docked overview card while the chat is too narrow for it, without saving", async () => {
		mockChatPageApi(MockChat);
		MockResizeObserver.reset();
		vi.stubGlobal("ResizeObserver", MockResizeObserver);
		const chatWidth = mockWideChat();
		// The right panel and the window resize the chat the same way.
		const resizeChat = (width: number) => {
			chatWidth.mockReturnValue(width);
			act(() => {
				for (const observer of MockResizeObserver.instances) {
					observer.simulateResize(width);
				}
			});
		};
		const updatePreferences = vi.spyOn(API, "updateUserPreferenceSettings");
		const user = userEvent.setup();
		renderChatPage(MockChat);
		await waitForLoadedChat();
		await findOverviewToggle({ expanded: true });

		resizeChat(1000);
		await user.click(await findOverviewToggle({ expanded: false }));
		await findOverviewToggle({ expanded: true });

		resizeChat(1920);
		await findOverviewToggle({ expanded: true });
		resizeChat(1000);
		await findOverviewToggle({ expanded: false });

		expect(updatePreferences).not.toHaveBeenCalled();
	});

	it("shows the overview card on top of a narrow chat until Escape or a press outside, without saving", async () => {
		mockChatPageApi(MockChat);
		const updatePreferences = vi.spyOn(API, "updateUserPreferenceSettings");
		const user = userEvent.setup();
		renderChatPage(MockChat);
		const transcript = await waitForLoadedChat();

		await user.click(await findOverviewToggle({ expanded: false }));
		await findOverviewToggle({ expanded: true });
		await user.keyboard("{Escape}");
		await findOverviewToggle({ expanded: false });

		await user.click(await findOverviewToggle({ expanded: false }));
		await user.click(
			within(
				await screen.findByRole("complementary", { name: "Overview" }),
			).getByRole("heading", { name: "Overview" }),
		);
		await findOverviewToggle({ expanded: true });
		await user.click(transcript);
		await findOverviewToggle({ expanded: false });

		expect(updatePreferences).not.toHaveBeenCalled();
	});

	it("keeps the overview overlay open through a filter choice and a press inside the preview", async () => {
		mockChatPageApi(MockChat);
		mockOlderMessages();
		vi.spyOn(API.experimental, "getChatAttachments").mockResolvedValue({
			attachments: [
				MockChatAttachment,
				{
					...MockChatAttachment,
					message_id: 2,
					role: "assistant",
					file: {
						type: "file",
						media_type: "image/png",
						name: "chart.png",
						file_id: "chart",
					},
				},
			],
		});
		const user = userEvent.setup();
		renderChatPage(MockChat);
		await waitForLoadedChat();
		await user.click(await findOverviewToggle({ expanded: false }));

		const filter = await screen.findByRole("button", {
			name: "Filter attachments: All",
		});
		await user.click(filter);
		await user.click(
			await screen.findByRole("menuitemradio", { name: /^Agent/ }),
		);
		await waitFor(() => expect(filter).toHaveFocus());
		expect(filter).toHaveAccessibleName("Filter attachments: Agent");

		const thumbnail = screen.getByRole("button", { name: "View chart.png" });
		await user.click(thumbnail);
		await user.click(
			await screen.findByRole("img", { name: "Attachment preview" }),
		);
		await user.keyboard("{Escape}");
		await waitFor(() => expect(thumbnail).toHaveFocus());
	});

	it("leaves Escape to an open menu, then closes the overview card on top of the chat and returns focus to its toggle", async () => {
		mockChatPageApi(mockPullRequestChat);
		const user = userEvent.setup();
		renderChatPage(mockPullRequestChat);
		await waitForLoadedChat();
		await user.click(await findOverviewToggle({ expanded: false }));

		screen.getByRole("button", { name: "Open agent actions" }).focus();
		await user.keyboard("{Enter}");
		await screen.findByRole("menu");
		await user.keyboard("{Escape}");
		await findOverviewToggle({ expanded: true });

		within(screen.getByRole("complementary", { name: "Overview" }))
			.getByRole("button", { name: "1 branch" })
			.focus();
		await user.keyboard("{Escape}");
		expect(await findOverviewToggle({ expanded: false })).toHaveFocus();
	});

	it("closes the overview card on top of the chat when a row opens the panel, and keeps it when the panel is already open", async () => {
		mockChatPageApi(mockPullRequestChat);
		const user = userEvent.setup();
		renderChatPage(mockPullRequestChat);
		await waitForLoadedChat();
		const clickPullRequestRow = async () =>
			user.click(
				within(
					await screen.findByRole("complementary", { name: "Overview" }),
				).getByRole("button", { name: /#123/ }),
			);

		await user.click(await findOverviewToggle({ expanded: false }));
		await user.click(await screen.findByRole("button", { name: "1 branch" }));
		await clickPullRequestRow();
		expect(screen.getByRole("tab", { name: "Git" })).toHaveFocus();
		await findOverviewToggle({ expanded: false });

		await user.click(await findOverviewToggle({ expanded: false }));
		await clickPullRequestRow();
		expect(screen.getByRole("tab", { name: "Git" })).toHaveFocus();
		await findOverviewToggle({ expanded: true });
	});

	it("keeps focus on the panel toggle when the panel takes it over from the top bar and gives it back", async () => {
		mockChatPageApi(MockChat);
		const user = userEvent.setup();
		renderChatPage(MockChat);
		await waitForLoadedChat();
		const findPanelToggle = (expanded: boolean) =>
			screen.findByRole("button", { name: "Toggle panel", expanded });

		(await findPanelToggle(false)).focus();
		await user.keyboard("{Enter}");
		expect(await findPanelToggle(true)).toHaveFocus();

		await user.keyboard("{Enter}");
		expect(await findPanelToggle(false)).toHaveFocus();
	});

	it("opens a pull request row's diff in the Git tab", async () => {
		const mockOtherRef = {
			...MockChatDiffStatus,
			git_branch: "feat/other",
			pr_number: 23020,
			url: "https://github.com/coder/coder/pull/23020",
		};
		const mockTwoPullRequestsChat = {
			...MockChat,
			diff_status: MockChatDiffStatus,
			diff_statuses: [mockOtherRef, MockChatDiffStatus],
		};
		mockChatPageApi(mockTwoPullRequestsChat);
		mockWideChat();
		const getDiff = vi
			.spyOn(API.experimental, "getChatDiffContents")
			.mockResolvedValue({ chat_id: mockTwoPullRequestsChat.id });
		const user = userEvent.setup();
		renderChatPage(mockTwoPullRequestsChat);
		await waitForLoadedChat();

		const card = await screen.findByRole("complementary", {
			name: "Overview",
		});
		await user.click(within(card).getByRole("button", { name: "2 branches" }));
		await user.click(within(card).getByRole("button", { name: /#23020/ }));

		await waitFor(() =>
			expect(getDiff).toHaveBeenLastCalledWith(
				mockTwoPullRequestsChat.id,
				expect.objectContaining({
					remote_origin: mockOtherRef.remote_origin,
					git_branch: mockOtherRef.git_branch,
				}),
				expect.any(AbortSignal),
			),
		);
		expect(screen.getByRole("link", { name: "View PR" })).toHaveAttribute(
			"href",
			mockOtherRef.url,
		);
	});

	it("copies a PR link from the overview context menu without opening the panel", async () => {
		mockChatPageApi(mockPullRequestChat);
		const user = userEvent.setup();
		const writeText = vi.spyOn(navigator.clipboard, "writeText");
		renderChatPage(mockPullRequestChat);
		await waitForLoadedChat();
		await user.click(await findOverviewToggle({ expanded: false }));
		const card = await screen.findByRole("complementary", { name: "Overview" });
		await user.click(
			within(card).getByRole("button", { name: "1 branch", expanded: false }),
		);
		await user.pointer({
			keys: "[MouseRight]",
			target: within(card).getByRole("button", { name: /#123/ }),
		});
		await user.click(
			await screen.findByRole("menuitem", { name: "Copy link" }),
		);
		expect(writeText).toHaveBeenCalledExactlyOnceWith(MockChatDiffStatus.url);
		screen.getByRole("button", { name: "Toggle panel", expanded: false });
	});

	it("leaves a pull request row the Git panel cannot select as text", async () => {
		const mockLegacyRef = {
			...MockChatDiffStatus,
			remote_origin: "",
			git_branch: "",
			pr_number: 23019,
			url: "https://github.com/coder/coder/pull/23019",
		};
		const mockLegacyRefChat = {
			...MockChat,
			diff_status: MockChatDiffStatus,
			diff_statuses: [mockLegacyRef, MockChatDiffStatus],
		};
		mockChatPageApi(mockLegacyRefChat);
		mockWideChat();
		const user = userEvent.setup();
		renderChatPage(mockLegacyRefChat);
		await waitForLoadedChat();

		const card = await screen.findByRole("complementary", {
			name: "Overview",
		});
		await user.click(within(card).getByRole("button", { name: "2 branches" }));
		await user.click(within(card).getByText(/^#23019/));

		expect(screen.getByRole("tab", { name: "Git" })).not.toHaveFocus();
		screen.getByRole("button", { name: "Toggle panel", expanded: false });
	});

	it("retries the overview card's earlier attachments after a failure", async () => {
		mockChatPageApi(MockChat);
		mockWideChat();
		mockOlderMessages();
		const getChatAttachments = vi
			.spyOn(API.experimental, "getChatAttachments")
			.mockRejectedValueOnce(new Error("Failed to get chat attachments."))
			.mockResolvedValueOnce({ attachments: [] });
		const user = userEvent.setup();
		renderChatPage(MockChat);
		await waitForLoadedChat();

		const card = await screen.findByRole("complementary", {
			name: "Overview",
		});
		await user.click(
			await within(card).findByRole("button", { name: "Retry" }),
		);

		await waitFor(() => expect(getChatAttachments).toHaveBeenCalledTimes(2));
	});

	it.each([
		{ name: "saves the tab a click selects", archived: false, saved: "git" },
		{
			// Archiving clears the saved tab so that an unarchived chat opens on
			// the default one.
			name: "does not save a tab selected in an archived chat",
			archived: true,
			saved: null,
		},
	])("$name", async ({ archived, saved }) => {
		const mockChat = { ...MockChat, archived };
		localStorage.setItem(RIGHT_PANEL_OPEN_KEY, "true");
		mockChatPageApi(mockChat);
		const user = userEvent.setup();
		renderChatPage(mockChat);

		await user.click(await screen.findByRole("tab", { name: "Git" }));

		expect(getPersistedSidebarTabId(mockChat.id)).toBe(saved);
	});

	it("keeps a saved tab that the chat cannot show, for when the tab returns", async () => {
		localStorage.setItem(RIGHT_PANEL_OPEN_KEY, "true");
		savePersistedSidebarTabId(MockChat.id, "terminal");
		mockChatPageApi(MockChat);
		renderChatPage(MockChat);

		// A chat without a workspace has no Terminal tab, so Git shows instead.
		await screen.findByRole("tab", { name: "Git", selected: true });

		expect(getPersistedSidebarTabId(MockChat.id)).toBe("terminal");
	});

	describe("terminal tabs", () => {
		const mockWorkspaceChat: Chat = {
			...MockChat,
			workspace_id: MockWorkspace.id,
			agent_id: MockWorkspaceAgent.id,
		};
		const mockTerminalServer = () =>
			mockWebSocketServer(
				`/api/v2/workspaceagents/${MockWorkspaceAgent.id}/pty`,
			);
		const reconnectionTokenOf = (connection: { url: URL }) =>
			connection.url.searchParams.get("reconnect");
		// A terminal takes keyboard focus on an animation frame.
		const nextAnimationFrame = () =>
			act(() => new Promise(requestAnimationFrame));
		const renderWithPanelOpenOn = (tabId: string) => {
			localStorage.setItem(RIGHT_PANEL_OPEN_KEY, "true");
			savePersistedSidebarTabId(mockWorkspaceChat.id, tabId);
			mockChatPageApi(mockWorkspaceChat);
			return renderChatPage(mockWorkspaceChat);
		};

		it("keeps the built-in Terminal's reconnection token when its tab is closed, and replaces it when its shell exits", async () => {
			const terminalServer = mockTerminalServer();
			const user = userEvent.setup();
			const page = renderWithPanelOpenOn("terminal");
			const clickNewTerminal = () =>
				user.click(screen.getByRole("button", { name: "New terminal tab" }));

			const first = await terminalServer.connection(0);
			expect(reconnectionTokenOf(first)).toBe(mockWorkspaceChat.id);

			await user.click(
				screen.getByRole("button", { name: "Close Terminal tab" }),
			);
			await clickNewTerminal();
			const reattached = await terminalServer.connection(1);
			expect(reconnectionTokenOf(reattached)).toBe(mockWorkspaceChat.id);

			await screen.findByRole("tab", { name: "Terminal", selected: true });
			screen.getByLabelText("Terminal input").focus();
			reattached.close(4000, "0");
			await waitFor(() =>
				expect(getPersistedDefaultTerminalHidden(mockWorkspaceChat.id)).toBe(
					true,
				),
			);
			await waitFor(() =>
				expect(screen.getByRole("tab", { name: "Git" })).toHaveFocus(),
			);
			await clickNewTerminal();
			const replaced = await terminalServer.connection(2);
			const reconnectionToken = reconnectionTokenOf(replaced);
			expect(reconnectionToken).not.toBe(mockWorkspaceChat.id);
			expect(
				getPersistedDefaultTerminalReconnectionToken(mockWorkspaceChat.id),
			).toBe(reconnectionToken);

			page.unmount();
			renderWithPanelOpenOn("terminal");
			const reloaded = await terminalServer.connection(3);
			expect(reconnectionTokenOf(reloaded)).toBe(reconnectionToken);
		});

		it("closes a terminal tab when its shell exits, keeps a command app's tab, and moves the keyboard only if the terminal held it", async () => {
			const mockShellTab: UserRightPanelTab = {
				id: "terminal-shell",
				kind: "terminal",
				reconnectionToken: "shell-token",
			};
			const mockNextShellTab: UserRightPanelTab = {
				id: "terminal-next-shell",
				kind: "terminal",
				reconnectionToken: "next-shell-token",
			};
			const mockCommandTab: UserRightPanelTab = {
				id: "terminal-command",
				kind: "terminal",
				label: "Tests",
				reconnectionToken: "command-token",
				initialCommand: "make test",
			};
			savePersistedRightPanelTabs(mockWorkspaceChat.id, [
				mockShellTab,
				mockNextShellTab,
				mockCommandTab,
			]);
			const terminalServer = mockTerminalServer();
			const user = userEvent.setup();
			renderWithPanelOpenOn(mockShellTab.id);

			const shellConnection = await terminalServer.connection(0);
			expect(reconnectionTokenOf(shellConnection)).toBe(
				mockShellTab.reconnectionToken,
			);
			await nextAnimationFrame();
			const composer = screen.getByRole("textbox", { name: "Chat message" });
			composer.focus();
			shellConnection.close(4000, "1");
			await waitFor(() =>
				expect(getPersistedRightPanelTabs(mockWorkspaceChat.id)).toEqual([
					mockNextShellTab,
					mockCommandTab,
				]),
			);
			expect(
				getPersistedDefaultTerminalReconnectionToken(mockWorkspaceChat.id),
			).toBeNull();
			const nextShellConnection = await terminalServer.connection(1);
			expect(reconnectionTokenOf(nextShellConnection)).toBe(
				mockNextShellTab.reconnectionToken,
			);
			await nextAnimationFrame();
			expect(composer).toHaveFocus();

			await user.click(
				screen.getByRole("tab", { name: "Terminal 2", selected: true }),
			);
			await nextAnimationFrame();
			expect(screen.getByLabelText("Terminal input")).toHaveFocus();

			nextShellConnection.close(4000, "0");
			const commandConnection = await terminalServer.connection(2);
			expect(reconnectionTokenOf(commandConnection)).toBe(
				mockCommandTab.reconnectionToken,
			);
			await nextAnimationFrame();
			expect(screen.getByLabelText("Terminal input")).toHaveFocus();

			commandConnection.close(4000, "0");
			await screen.findByText("The process exited with code 0.");
			expect(getPersistedRightPanelTabs(mockWorkspaceChat.id)).toEqual([
				mockCommandTab,
			]);
		});
	});

	describe("queued message editing", () => {
		const row = {
			...MockChatQueuedMessage,
			id: 7,
			chat_id: MockChat.id,
			content: [{ type: "text" as const, text: "queued text" }],
		};
		const draftKey = `agents.draft-input.${MockChat.id}`;
		const savedEditKey = `${draftKey}.queued.${row.id}`;

		// Opens the row's edit and types into it, so the typed text is saved.
		const editAndType = async (page: ReturnType<typeof renderQueuedChat>) => {
			await page.rowAction("Edit");
			await waitFor(() =>
				expect(page.composer().textContent).toBe("queued text"),
			);
			await page.type(" edit");
			await waitFor(() =>
				expect(localStorage.getItem(savedEditKey)).not.toBeNull(),
			);
		};

		// Tab b renders after tab a typed into its edit, so b follows the edit
		// and loads the typed text.
		it.each([
			["gives its own draft back", ""],
			["keeps text it typed there as a draft", " more"],
		])(
			"when another tab's edit ends, a tab that followed it %s",
			async (_name, typedInB) => {
				const a = renderQueuedChat({ queuedMessages: [row] });
				await a.view.findByRole("button", { name: "Send now" });
				await a.type("draft");
				await editAndType(a);

				const b = renderQueuedChat({
					queuedMessages: [{ ...row, editing_since: "2024-01-01T00:00:00Z" }],
				});
				await b.view.findByRole("button", { name: "Editing" });
				await waitFor(() =>
					expect(b.composer().textContent).toBe("queued text edit"),
				);
				if (typedInB) {
					await b.type(typedInB);
				}
				await b.publish({
					type: "queue_update",
					chat_id: MockChat.id,
					queued_messages: [row],
					snapshot_version: 2,
				});

				const expected = typedInB ? `queued text edit${typedInB}` : "draft";
				await waitFor(() => expect(b.composer().textContent).toBe(expected));
				expect(parseStoredDraft(localStorage.getItem(draftKey)).text).toBe(
					expected,
				);
				expect(localStorage.getItem(savedEditKey)).toBeNull();
			},
		);

		it.each([
			[
				"restores the typed text while the row is unchanged",
				"queued text",
				"queued text edit",
			],
			[
				"loads the row's content when another client saved it since the text was typed",
				"saved elsewhere",
				"saved elsewhere",
			],
		])("Edit after a reload %s", async (_name, rowText, expected) => {
			const before = renderQueuedChat({ queuedMessages: [row] });
			await editAndType(before);
			before.unmount();

			const after = renderQueuedChat({
				queuedMessages: [
					{ ...row, content: [{ type: "text", text: rowText }] },
				],
			});
			await after.rowAction("Edit");

			await waitFor(() => expect(after.composer().textContent).toBe(expected));
			expect(localStorage.getItem(savedEditKey) !== null).toBe(
				rowText === "queued text",
			);
		});

		it.each([
			["Remove from queue", "deleteChatQueuedMessage"],
			["Send now", "promoteChatQueuedMessage"],
		] as const)(
			"%s on the row being edited discards the typed text and gives the draft back",
			async (action, request) => {
				const page = renderQueuedChat({ queuedMessages: [row] });
				await screen.findByRole("button", { name: "Send now" });
				await page.type("draft");
				expect(page.composer().textContent).toBe("draft");
				await editAndType(page);

				await page.rowAction(action);

				await waitFor(() =>
					expect(page[request]).toHaveBeenCalledWith(MockChat.id, row.id),
				);
				await waitFor(() => expect(page.composer().textContent).toBe("draft"));
				expect(page.editChatQueuedMessage).not.toHaveBeenCalledWith(
					MockChat.id,
					row.id,
					expect.objectContaining({ content: expect.anything() }),
				);
				expect(localStorage.getItem(savedEditKey)).toBeNull();
			},
		);

		// The row was queued with another model than the one the picker shows.
		it.each([
			[
				"keeps the row's model when the picker is untouched",
				"model-b",
				undefined,
				undefined,
			],
			[
				"sends the model picked during the edit",
				"model-b",
				"Model C",
				"model-c",
			],
			[
				"sends the picker's model when the row's model is no longer available",
				"model-deleted",
				undefined,
				MockChat.last_model_config_id,
			],
		])(
			"saving a queued edit %s",
			async (_name, rowModel, pickModelName, wantModelConfigID) => {
				const page = renderQueuedChat({
					queuedMessages: [{ ...row, model_config_id: rowModel }],
					models: [
						{
							...MockChatModel,
							id: MockChat.last_model_config_id,
							display_name: "Model A",
						},
						{ ...MockChatModel, id: "model-b", display_name: "Model B" },
						{ ...MockChatModel, id: "model-c", display_name: "Model C" },
					],
				});
				await page.rowAction("Edit");
				await waitFor(() =>
					expect(page.composer().textContent).toBe("queued text"),
				);
				if (pickModelName) {
					await page.user.click(
						screen.getByRole("combobox", { name: "Model A" }),
					);
					await page.user.click(
						within(await screen.findByRole("listbox")).getByRole("option", {
							name: new RegExp(pickModelName),
						}),
					);
				}
				await page.type(" edit");
				await page.user.click(
					screen.getByRole("button", { name: "Save edit" }),
				);

				await waitFor(() =>
					expect(page.editChatQueuedMessage).toHaveBeenCalledWith(
						MockChat.id,
						row.id,
						expect.objectContaining({
							content: expect.anything(),
							model_config_id: wantModelConfigID,
						}),
					),
				);
				expect(localStorage.getItem(savedEditKey)).toBeNull();
			},
		);

		// react-query delivers the failed request's state to the page on a
		// scheduler it owns, which may run before the request's own error
		// handlers. On a 404 the row is gone, and another client's edit of
		// another row follows.
		const otherRow = {
			...row,
			id: 8,
			content: [{ type: "text" as const, text: "other row" }],
		};
		it.each([
			["", defaultScheduler, 409, [row]],
			[
				" when the page sees the failure before the request's handlers",
				queueMicrotask,
				409,
				[row],
			],
			[" or of another row after a 404", defaultScheduler, 404, [otherRow]],
		])(
			"an Edit the server refuses leaves the composer as it was, so it does not open another client's edit of the row%s",
			async (_name, scheduler, status, queueAfter) => {
				notifyManager.setScheduler(scheduler);
				onTestFinished(() => notifyManager.setScheduler(defaultScheduler));
				const page = renderQueuedChat({ queuedMessages: [row] });
				await screen.findByRole("button", { name: "Send now" });
				await page.type("draft");
				// Cancelling an edit leaves the composer writing a new message.
				await page.rowAction("Edit");
				await waitFor(() =>
					expect(page.composer().textContent).toBe("queued text"),
				);
				await page.user.keyboard("{Escape}");
				await waitFor(() => expect(page.composer().textContent).toBe("draft"));

				page.editChatQueuedMessage.mockRejectedValueOnce({
					...mockApiError({ message: "Another edit is open." }),
					status,
				});
				await page.rowAction("Edit");
				await waitFor(() =>
					expect(page.editChatQueuedMessage).toHaveBeenCalledTimes(3),
				);
				await waitFor(() => expect(page.composer().textContent).toBe("draft"));

				await page.publish({
					type: "queue_update",
					chat_id: MockChat.id,
					queued_messages: queueAfter.map((queued) => ({
						...queued,
						editing_since: "2024-01-01T00:00:00Z",
					})),
					snapshot_version: 2,
				});
				await screen.findByRole("button", { name: "Editing" });
				expect(page.composer().textContent).toBe("draft");
			},
		);

		// The row leaves the queue only at a queue update, so Edit can begin
		// the edit again.
		it.each([
			[404, "Queued message was already sent or removed."],
			[409, "Another edit is open."],
		])(
			"an Edit refused with %i reports it and can be retried",
			async (status, message) => {
				const toastError = vi.spyOn(toast, "error");
				const page = renderQueuedChat({ queuedMessages: [row] });
				page.editChatQueuedMessage.mockRejectedValueOnce({
					...mockApiError({ message: "Another edit is open." }),
					status,
				});

				await page.rowAction("Edit");
				await waitFor(() => expect(toastError).toHaveBeenCalledWith(message));
				await page.rowAction("Edit");

				await waitFor(() =>
					expect(page.editChatQueuedMessage).toHaveBeenCalledTimes(2),
				);
			},
		);

		it("reports a failed Remove from queue", async () => {
			const toastError = vi.spyOn(toast, "error");
			const page = renderQueuedChat({ queuedMessages: [row] });
			page.deleteChatQueuedMessage.mockRejectedValueOnce(
				mockApiError({ message: "Delete failed." }),
			);

			await page.rowAction("Remove from queue");

			await waitFor(() =>
				expect(toastError).toHaveBeenCalledWith("Delete failed."),
			);
		});
	});

	it("reports a failed promote and keeps the row queued", async () => {
		vi.spyOn(API.experimental, "getChatProjectSkills").mockResolvedValue([]);
		const promote = vi
			.spyOn(API.experimental, "promoteChatQueuedMessage")
			.mockRejectedValue(mockApiError({ message: "promote failed" }));
		const user = userEvent.setup();

		mockChatPageApi(mockProjectChat, [MockChatQueuedMessage]);
		renderChatPage(mockProjectChat);

		await user.click(await screen.findByRole("button", { name: "Send now" }));
		await waitFor(() =>
			expect(outletContext.setChatErrorReason).toHaveBeenCalledWith(
				mockProjectChat.id,
				expect.objectContaining({ message: "promote failed" }),
			),
		);
		// The row is listed again, so it can be promoted again.
		await user.click(screen.getByRole("button", { name: "Send now" }));
		await waitFor(() => expect(promote).toHaveBeenCalledTimes(2));
	});

	describe("open_preview results", () => {
		const mockPreviewChat: Chat = {
			...MockChat,
			workspace_id: MockWorkspace.id,
			agent_id: MockWorkspaceAgent.id,
		};

		const previewExchange = (
			id: number,
			result: { title: string } & Record<string, unknown>,
			mcpServerConfigId?: string,
		): TypesGen.ChatMessage[] => [
			{
				...MockChatMessage,
				chat_id: mockPreviewChat.id,
				id,
				role: "assistant",
				content: [
					{
						type: "tool-call",
						tool_call_id: `call-${id}`,
						tool_name: "open_preview",
						mcp_server_config_id: mcpServerConfigId,
						args: { title: result.title },
					},
				],
			},
			{
				...MockChatMessage,
				chat_id: mockPreviewChat.id,
				id: id + 1,
				role: "tool",
				content: [
					{
						type: "tool-result",
						tool_call_id: `call-${id}`,
						tool_name: "open_preview",
						mcp_server_config_id: mcpServerConfigId,
						result,
					},
				],
			},
		];

		const previewEvents = (
			id: number,
			title: string,
			overrides: Record<string, unknown> = {},
			mcpServerConfigId?: string,
		): TypesGen.ChatStreamEvent[] =>
			previewExchange(
				id,
				{
					...MockOpenPreviewResult,
					title,
					...overrides,
				},
				mcpServerConfigId,
			).map((message) => ({
				type: "message",
				chat_id: mockPreviewChat.id,
				message,
			}));

		const renderPreviewChat = ({
			messages = [],
			showTerminal = false,
			chat = mockPreviewChat,
			workspace = MockWorkspace,
			experiments = ["open-preview"],
			collapseAssistantSteps = false,
		}: {
			messages?: readonly TypesGen.ChatMessage[];
			showTerminal?: boolean;
			chat?: Chat;
			workspace?: TypesGen.Workspace;
			experiments?: readonly string[];
			collapseAssistantSteps?: boolean;
		}) => {
			server.use(
				http.get("/api/v2/experiments", () => HttpResponse.json(experiments)),
			);
			const publish = mockChatPageApi(chat);
			vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue({
				...MockUserPreferenceSettings,
				collapse_assistant_steps: collapseAssistantSteps,
			});
			vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
				messages: [...messages],
				queued_messages: [],
				has_more: false,
				snapshot_version: 1,
			});
			vi.spyOn(API, "getWorkspace").mockResolvedValue(workspace);
			vi.spyOn(apiModule, "watchWorkspace").mockImplementation(
				() =>
					new OneWayWebSocket({
						apiRoute: `/api/v2/workspaces/${MockWorkspace.id}/watch-ws`,
						websocketInit: (url, protocol) =>
							createMockWebSocket(url, protocol)[0],
					}),
			);
			const getAddress = vi
				.spyOn(API.experimental, "getPreviewAddress")
				.mockResolvedValue(MockPreviewAddressResponse);
			const signIn = vi
				.spyOn(API.experimental, "signInToPreview")
				.mockResolvedValue(MockPreviewSignInResponse);
			savePersistedDefaultTerminalHidden(chat.id, !showTerminal);
			renderChatPage(chat);
			return { user: userEvent.setup(), getAddress, signIn, publish };
		};

		// The dashboard's frame for a preview tab, which a reload replaces.
		const previewFrame = (label: string) =>
			within(screen.getByRole("tabpanel", { name: label })).getByTitle(label);

		const mockRunningStatus = {
			type: "status",
			chat_id: mockPreviewChat.id,
			status: { status: "running" },
		} satisfies TypesGen.ChatStreamEvent;
		const renderLiveChat = async (showTerminal = false) => {
			const page = renderPreviewChat({
				messages: previewExchange(10, MockOpenPreviewResult),
				showTerminal,
			});
			await screen.findByRole("button", { name: "Open preview" });
			await page.publish(mockRunningStatus);
			return page;
		};

		it("auto-opens only previews received while viewing the chat", async () => {
			const { publish, getAddress } = renderPreviewChat({
				messages: previewExchange(10, MockOpenPreviewResult),
			});
			await screen.findByRole("button", { name: "Open preview" });
			await publish(previewEvents(12, "Replayed"), mockRunningStatus);
			await screen.findByText("Replayed");
			const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
			await publish(previewEvents(14, "Background"));
			await screen.findByText("Background");
			hidden.mockRestore();
			expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([]);
			expect(getAddress).not.toHaveBeenCalled();

			const composer = screen.getByRole("textbox", { name: "Chat message" });
			composer.focus();
			await publish(previewEvents(16, "Live"));
			await waitFor(() => expect(getAddress).toHaveBeenCalledOnce());
			expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([
				expect.objectContaining({ kind: "preview", label: "Live" }),
			]);
			expect(composer).toHaveFocus();
		});

		it("keeps the focused preview mounted when the same URL arrives again", async () => {
			const { publish } = await renderLiveChat();
			await publish(previewEvents(12, "Live"));
			const frame = await waitFor(() => previewFrame("Live"));
			frame.focus();
			await publish(previewEvents(14, "Updated"));
			await screen.findAllByText("Updated");
			expect(frame).toHaveFocus();
		});

		it("relabels one preview when two WebSocket messages open the same URL before a render", async () => {
			const { publish } = await renderLiveChat();
			await publish(previewEvents(12, "First"), previewEvents(14, "Second"));
			const tabs = getPersistedRightPanelTabs(mockPreviewChat.id);
			expect(tabs.map((tab) => tab.label)).toEqual(["Second"]);
			expect(getPersistedSidebarTabId(mockPreviewChat.id)).toBe(tabs[0].id);
		});

		it("opens matching URLs from one WebSocket message and selects the last matching preview", async () => {
			const { publish } = await renderLiveChat();
			await publish([
				...previewEvents(12, "First"),
				...previewEvents(14, "Second", { url_path: "/admin" }),
				...previewEvents(16, "Other workspace", {
					workspace_id: "other-workspace",
				}),
				...previewEvents(18, "Other agent", { agent_name: "other-agent" }),
				...previewEvents(20, "MCP preview", { url_path: "/mcp" }, "mcp-server"),
			]);
			const tabs = getPersistedRightPanelTabs(mockPreviewChat.id);
			expect(tabs.map((tab) => tab.label)).toEqual(["First", "Second"]);
			expect(getPersistedSidebarTabId(mockPreviewChat.id)).toBe(tabs[1].id);
		});

		it.each(["narrow", "expanded"])(
			"skips live previews when the %s layout would hide the chat",
			async (mode) => {
				if (mode === "narrow") {
					const matchMedia = window.matchMedia.bind(window);
					vi.spyOn(window, "matchMedia").mockImplementation((query) =>
						query === belowLgViewportMediaQuery
							? { ...matchMedia(query), matches: true }
							: matchMedia(query),
					);
				}
				localStorage.setItem(RIGHT_PANEL_OPEN_KEY, String(mode === "expanded"));
				const { publish, user } = await renderLiveChat();
				if (mode === "expanded") {
					await user.click(await screen.findByLabelText("Expand panel"));
					await user.click(screen.getByLabelText("Toggle panel"));
				}
				await publish(previewEvents(12, "Live"));
				await screen.findAllByText("Live");
				expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([]);
				expect(localStorage.getItem(RIGHT_PANEL_OPEN_KEY)).toBe("false");
			},
		);

		it.each(["tab bar", "Add panel menu"])(
			"keeps the selected tab while the %s has focus",
			async (target) => {
				localStorage.setItem(RIGHT_PANEL_OPEN_KEY, "true");
				const { publish, user } = await renderLiveChat();
				const gitTab = screen.getByRole("tab", { name: "Git" });
				await user.click(gitTab);
				expect(gitTab).toHaveFocus();
				if (target === "Add panel menu") {
					await user.click(screen.getByRole("button", { name: "Add panel" }));
					await user.keyboard("{ArrowDown}");
					await screen.findByRole("menu");
				}
				await publish(previewEvents(12, "Live"));
				expect(
					getPersistedRightPanelTabs(mockPreviewChat.id).map(
						(tab) => tab.label,
					),
				).toEqual(["Live"]);
				expect(getPersistedSidebarTabId(mockPreviewChat.id)).toBe("git");

				if (target === "Add panel menu") {
					await user.keyboard("{Escape}");
				}
				const composer = screen.getByRole("textbox", { name: "Chat message" });
				await user.click(composer);
				await publish(previewEvents(14, "Updated"));
				const [tab] = getPersistedRightPanelTabs(mockPreviewChat.id);
				expect(getPersistedSidebarTabId(mockPreviewChat.id)).toBe(tab.id);
				expect(composer).toHaveFocus();
			},
		);

		it("adds a live preview without switching away from a focused terminal", async () => {
			mockWebSocketServer(
				`/api/v2/workspaceagents/${MockWorkspaceAgent.id}/pty`,
			);
			localStorage.setItem(RIGHT_PANEL_OPEN_KEY, "true");
			savePersistedSidebarTabId(mockPreviewChat.id, "terminal");
			const { publish } = await renderLiveChat(true);
			const input = await screen.findByLabelText("Terminal input");
			input.focus();
			await publish(previewEvents(12, "Live"));
			expect(
				getPersistedRightPanelTabs(mockPreviewChat.id).map((tab) => tab.label),
			).toEqual(["Live"]);
			expect(getPersistedSidebarTabId(mockPreviewChat.id)).toBe("terminal");
			expect(input).toHaveFocus();
		});

		it("opens a result's tab from its row once", async () => {
			const tab: NewPreviewTab = {
				kind: "preview",
				label: MockOpenPreviewResult.title,
				workspaceId: MockWorkspace.id,
				agentName: MockWorkspaceAgent.name,
				slug: MockOpenPreviewResult.preview_slug,
				urlPath: "/docs?page=2",
			};
			const page = renderPreviewChat({
				messages: previewExchange(10, {
					...MockOpenPreviewResult,
					url_path: "/docs?page=2",
				}),
			});
			const openButton = await screen.findByRole("button", {
				name: "Open preview",
			});

			await page.user.click(openButton);
			await page.user.click(openButton);

			await waitFor(() =>
				expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([
					expect.objectContaining(tab),
				]),
			);
			expect(getPersistedSidebarTabId(mockPreviewChat.id)).toBe(
				getPersistedRightPanelTabs(mockPreviewChat.id)[0]?.id,
			);
			expect(screen.getByRole("tab", { name: tab.label })).toHaveFocus();
			await waitFor(() => expect(page.getAddress).toHaveBeenCalled());
			// The frame loads with the browser's preview session and signs in
			// only if the preview host asks.
			expect(page.signIn).not.toHaveBeenCalled();
		});

		it("renames an open preview's tab and reloads it each time it opens", async () => {
			const page = renderPreviewChat({
				messages: [
					...previewExchange(10, MockOpenPreviewResult),
					...previewExchange(12, {
						...MockOpenPreviewResult,
						title: "Docs v2",
					}),
				],
			});
			const [firstButton, newerButton] = await screen.findAllByRole("button", {
				name: "Open preview",
			});
			await page.user.click(firstButton);
			const firstFrame = await waitFor(() => previewFrame("Docs site"));

			await page.user.click(newerButton);

			await waitFor(() =>
				expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([
					expect.objectContaining({ kind: "preview", label: "Docs v2" }),
				]),
			);
			const newerFrame = await waitFor(() => previewFrame("Docs v2"));
			expect(newerFrame).not.toBe(firstFrame);
			expect(firstFrame).not.toBeInTheDocument();

			// Opening the same result again reloads it too, with the existing
			// preview session.
			await page.user.click(newerButton);
			await waitFor(() => expect(previewFrame("Docs v2")).not.toBe(newerFrame));
			expect(page.signIn).not.toHaveBeenCalled();
		});

		it("keeps a result's Open preview button out of collapsed steps", async () => {
			const message = (
				id: number,
				part: TypesGen.ChatMessagePart,
			): TypesGen.ChatMessage => ({
				...MockChatMessage,
				chat_id: mockPreviewChat.id,
				id,
				role: part.type === "tool-result" ? "tool" : "assistant",
				content: [part],
			});
			const build = { tool_call_id: "call-6", tool_name: "execute" };
			const page = renderPreviewChat({
				collapseAssistantSteps: true,
				messages: [
					{ ...MockChatMessage, chat_id: mockPreviewChat.id },
					message(6, { type: "tool-call", ...build, args: { command: "ls" } }),
					message(7, { type: "tool-result", ...build, result: { ok: true } }),
					...previewExchange(10, MockOpenPreviewResult),
					message(12, { type: "text", text: "The docs are up." }),
				],
			});
			// The build step folds into a summary once the setting applies.
			await screen.findByRole("button", { name: /^Completed/ });

			await page.user.click(
				await screen.findByRole("button", { name: "Open preview" }),
			);
			expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toHaveLength(1);
		});

		it("offers no preview while the experiment is off", async () => {
			const page = renderPreviewChat({
				experiments: [],
				messages: previewExchange(10, MockOpenPreviewResult),
			});
			await screen.findByText(MockOpenPreviewResult.title);
			// The row settles once the chat's workspace loads, which is when
			// the owner would get the button.
			await waitFor(() => expect(API.getWorkspace).toHaveBeenCalled());

			for (const button of screen.queryAllByRole("button", {
				name: "Open preview",
			})) {
				await page.user.click(button);
			}

			expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([]);
			expect(page.getAddress).not.toHaveBeenCalled();
			expect(page.signIn).not.toHaveBeenCalled();
		});

		it("offers no preview of another workspace or agent to the owner", async () => {
			const page = renderPreviewChat({
				messages: [
					...previewExchange(10, {
						...MockOpenPreviewResult,
						workspace_id: "other-workspace",
					}),
					...previewExchange(12, {
						...MockOpenPreviewResult,
						agent_name: "other-agent",
					}),
				],
			});
			// Both rows settle once the chat's workspace and agent load.
			await screen.findAllByText(
				"This preview belongs to a different workspace or agent.",
			);

			for (const button of screen.queryAllByRole("button", {
				name: "Open preview",
			})) {
				await page.user.click(button);
			}

			expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([]);
			expect(page.getAddress).not.toHaveBeenCalled();
			expect(page.signIn).not.toHaveBeenCalled();
		});

		it.each([
			{ viewer: "a user the workspace is shared with", chat: mockPreviewChat },
			{
				viewer: "a reader of another user's shared chat",
				chat: { ...mockPreviewChat, owner_id: MockUserMember.id },
			},
		])("does not open previews for $viewer", async ({ chat }) => {
			const page = renderPreviewChat({
				chat,
				workspace: { ...MockWorkspace, owner_id: MockUserMember.id },
				messages: [
					...previewExchange(10, MockOpenPreviewResult),
					...previewExchange(12, {
						...MockOpenPreviewResult,
						workspace_id: "other-workspace",
					}),
				],
			});
			// The other workspace's row settles once the chat's workspace loads,
			// whoever views it, so the owner check has run by then.
			await screen.findByText(
				"This preview belongs to a different workspace or agent.",
			);

			for (const button of screen.queryAllByRole("button", {
				name: "Open preview",
			})) {
				await page.user.click(button);
			}

			expect(getPersistedRightPanelTabs(chat.id)).toEqual([]);
			expect(page.getAddress).not.toHaveBeenCalled();
			expect(page.signIn).not.toHaveBeenCalled();
		});

		it("opens the same preview at another URL path in its own tab", async () => {
			const page = renderPreviewChat({
				messages: [
					...previewExchange(10, MockOpenPreviewResult),
					...previewExchange(12, {
						...MockOpenPreviewResult,
						url_path: "/admin",
					}),
				],
			});
			const [rootButton, adminButton] = await screen.findAllByRole("button", {
				name: "Open preview",
			});

			await page.user.click(rootButton);
			await page.user.click(adminButton);

			await waitFor(() =>
				expect(
					getPersistedRightPanelTabs(mockPreviewChat.id).map((tab) =>
						tab.kind === "preview" ? tab.urlPath : tab.kind,
					),
				).toEqual([undefined, "/admin"]),
			);
		});

		it("loads a restored preview tab once it is shown", async () => {
			localStorage.setItem(RIGHT_PANEL_OPEN_KEY, "true");
			savePersistedRightPanelTabs(mockPreviewChat.id, [
				{
					id: "preview-docs",
					kind: "preview",
					label: "Docs site",
					workspaceId: MockWorkspace.id,
					agentName: MockWorkspaceAgent.name,
					slug: "preview--3000",
					urlPath: "/docs",
				},
			]);
			const page = renderPreviewChat({});
			const previewTab = await screen.findByRole("tab", { name: "Docs site" });
			expect(page.getAddress).not.toHaveBeenCalled();

			await page.user.click(previewTab);
			await waitFor(() => previewFrame("Docs site"));
			expect(page.getAddress).toHaveBeenCalledWith(
				MockWorkspace.id,
				expect.objectContaining({
					agent_name: MockWorkspaceAgent.name,
					preview_slug: "preview--3000",
					url_path: "/docs",
				}),
			);
		});
	});

	describe("history editing and error recovery", () => {
		it("only sends reasoning_effort on edit when changed during edit mode", async () => {
			const publish = mockChatPageApi(MockChat);
			vi.spyOn(API.experimental, "getChatModels").mockResolvedValue(
				MockChatReasoningModelCatalog,
			);
			const message5: TypesGen.ChatMessage = {
				...MockChatMessage,
				id: 5,
				chat_id: MockChat.id,
				model_config_id: MockChat.last_model_config_id,
				content: [{ type: "text", text: "Show an example edit" }],
			};
			const message6: TypesGen.ChatMessage = {
				...MockChatMessage,
				id: 6,
				chat_id: MockChat.id,
				role: "assistant",
				model_config_id: MockChat.last_model_config_id,
				content: [{ type: "text", text: "Here is the reply." }],
			};
			vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
				messages: [message5, message6],
				queued_messages: [],
				has_more: false,
				snapshot_version: 1,
			});
			const editChatMessage = vi
				.spyOn(API.experimental, "editChatMessage")
				.mockResolvedValue({ message: message5 });

			const user = userEvent.setup();
			renderChatPage(MockChat);

			const changeReasoningEffort = async (key: string) => {
				const modelSelector = await screen.findByRole("combobox", {
					name: "GPT-4o",
				});
				await user.click(modelSelector);
				const slider = await screen.findByRole("slider");
				slider.focus();
				await user.keyboard(key);
				await user.click(modelSelector);
			};
			await changeReasoningEffort("{ArrowRight}");
			await user.click(
				await screen.findByRole("button", { name: "Edit message" }),
			);
			await user.click(screen.getByRole("button", { name: "Save edit" }));
			await waitFor(() => {
				expect(editChatMessage).toHaveBeenCalledTimes(1);
				expect(
					screen.getByRole("textbox", { name: "Chat message" }),
				).toBeEnabled();
			});

			publish([
				{
					type: "history_reset",
					chat_id: MockChat.id,
					snapshot_version: 2,
					history_reset: { from_message_id: 5 },
				},
				{
					type: "message",
					chat_id: MockChat.id,
					snapshot_version: 2,
					message: { ...message5, id: 7 },
				},
				{
					type: "status",
					chat_id: MockChat.id,
					status: { status: "waiting" },
				},
			]);
			const replacement = await screen.findByTestId("chat-message-message:7");
			await user.click(
				within(replacement).getByRole("button", { name: "Edit message" }),
			);
			await changeReasoningEffort("{ArrowLeft}");
			await user.click(screen.getByRole("button", { name: "Save edit" }));
			await waitFor(() => {
				expect(editChatMessage).toHaveBeenCalledTimes(2);
			});

			expect(editChatMessage).toHaveBeenNthCalledWith(
				1,
				MockChat.id,
				5,
				expect.not.objectContaining({
					reasoning_effort: expect.anything(),
				}),
			);
			expect(editChatMessage).toHaveBeenNthCalledWith(
				2,
				MockChat.id,
				7,
				expect.objectContaining({ reasoning_effort: "medium" }),
			);
		});

		it("recovers a stale edited model to a usable local model", async () => {
			const staleModelId = "stale-model-config";
			const recoveryModelId = MockChatRecoveryModelCatalog.models[1].id;
			const staleChat: Chat = {
				...MockChat,
				last_model_config_id: staleModelId,
			};
			mockChatPageApi(staleChat);
			vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
				messages: [
					{
						...MockChatMessage,
						id: 5,
						chat_id: staleChat.id,
						model_config_id: staleModelId,
						content: [{ type: "text", text: "Edit this request" }],
					},
				],
				queued_messages: [],
				has_more: false,
				snapshot_version: 1,
			});
			vi.spyOn(API.experimental, "getChatModels").mockResolvedValue(
				MockChatRecoveryModelCatalog,
			);
			const editChatMessage = vi
				.spyOn(API.experimental, "editChatMessage")
				.mockResolvedValue({
					message: {
						...MockChatMessage,
						id: 5,
						chat_id: staleChat.id,
						model_config_id: recoveryModelId,
						content: [{ type: "text", text: "Edit this request" }],
					},
				});

			const user = userEvent.setup();
			renderChatPage(staleChat);

			await user.click(
				await screen.findByRole("button", { name: "Edit message" }),
			);
			await user.click(screen.getByRole("button", { name: "Save edit" }));

			await waitFor(() => {
				expect(editChatMessage).toHaveBeenCalledTimes(1);
			});
			expect(editChatMessage).toHaveBeenCalledWith(
				staleChat.id,
				5,
				expect.objectContaining({
					model_config_id: recoveryModelId,
				}),
			);
		});

		it("recovers from a chat load error when retrying", async () => {
			mockChatPageApi(MockChat);
			const getChat = vi
				.spyOn(API.experimental, "getChat")
				.mockRejectedValueOnce({
					...mockApiError({ message: "Internal server error." }),
					status: 500,
				})
				.mockResolvedValue(MockChat);

			const user = userEvent.setup();
			const { queryClient } = renderChatPage(MockChat);

			const retry = await screen.findByRole("button", { name: "Try again" });
			getChat.mockClear();
			await user.click(retry);

			await waitFor(() => {
				expect(getChat).toHaveBeenCalledWith(MockChat.id, expect.anything());
				expect(
					queryClient.getQueryState(chatEntityKey(MockChat.id))?.status,
				).toBe("success");
			});
		});
	});
});
