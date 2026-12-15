import { act, screen, waitFor, within } from "@testing-library/react";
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
import type * as TypesGen from "#/api/typesGenerated";
import type { Chat } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import {
	MockChat,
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
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockUserMember,
	MockUserPreferenceSettings,
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceAgentOutdated,
	MockWorkspaceResourceMultipleAgents,
	mockApiError,
} from "#/testHelpers/entities";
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

const outletContext: Partial<AgentsPageOutletContext> = {
	chatErrorReasons: {},
	setChatErrorReason: vi.fn(),
	clearChatErrorReason: vi.fn(),
	onChatReady: vi.fn(),
};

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
	chat = MockChat,
	models = [{ ...MockChatModel, id: chat.last_model_config_id }],
}: {
	queuedMessages: readonly TypesGen.ChatQueuedMessage[];
	chat?: TypesGen.Chat;
	models?: readonly TypesGen.ChatModel[];
}) => {
	const publish = mockChatStream(chat);
	vi.spyOn(API.experimental, "getChat").mockResolvedValue(chat);
	vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
		messages: [],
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

	const { container, unmount } = renderWithAuth(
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
			.getByRole("button", { name: /#123/ })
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
		await user.click(within(card).getByText(/#23019/));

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

		it("restores restrictions when the agent reopens a manually opened preview", async () => {
			const { publish, user, getAddress } = await renderLiveChat();
			const sandbox = `${MockPreviewAddressResponse.sandbox} allow-downloads allow-modals`;
			getAddress.mockResolvedValue({ ...MockPreviewAddressResponse, sandbox });
			await publish(previewEvents(12, "Live"));
			const frame = await waitFor(() => previewFrame("Live"));
			const [autoTab] = getPersistedRightPanelTabs(mockPreviewChat.id);
			const [, liveButton] = screen.getAllByRole("button", {
				name: "Open preview",
			});
			await user.click(liveButton);
			await waitFor(() => expect(previewFrame("Live")).not.toBe(frame));
			const tabs = getPersistedRightPanelTabs(mockPreviewChat.id);
			expect(autoTab).toMatchObject({ autoOpened: true });
			expect(tabs.map((tab) => tab.id)).toEqual([autoTab.id]);
			expect(tabs[0]).not.toMatchObject({ autoOpened: true });
			expect(previewFrame("Live").getAttribute("sandbox")).toBe(sandbox);

			screen.getByRole("textbox", { name: "Chat message" }).focus();
			await publish(previewEvents(14, "Updated"));
			const updated = await waitFor(() => previewFrame("Updated"));
			expect(updated.getAttribute("sandbox")).toBe(
				MockPreviewAddressResponse.sandbox,
			);
			expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([
				expect.objectContaining({ id: autoTab.id, autoOpened: true }),
			]);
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

		const renderRestoredPreview = async (agentName: string) => {
			localStorage.setItem(RIGHT_PANEL_OPEN_KEY, "true");
			savePersistedRightPanelTabs(mockPreviewChat.id, [
				{
					id: "preview-docs",
					kind: "preview",
					autoOpened: true,
					label: "Docs site",
					workspaceId: MockWorkspace.id,
					agentName,
					slug: "preview--3000",
					urlPath: "/docs",
				},
			]);
			const mockMultiAgentWorkspace = {
				...MockWorkspace,
				latest_build: {
					...MockWorkspace.latest_build,
					resources: [MockWorkspaceResourceMultipleAgents],
				},
			};
			const page = renderPreviewChat({ workspace: mockMultiAgentWorkspace });
			const sandbox = `${MockPreviewAddressResponse.sandbox} allow-downloads allow-modals`;
			page.getAddress.mockResolvedValue({
				...MockPreviewAddressResponse,
				sandbox,
			});
			const previewTab = await screen.findByRole("tab", { name: "Docs site" });
			expect(page.getAddress).not.toHaveBeenCalled();

			await page.user.click(previewTab);
			const frame = await waitFor(() => previewFrame("Docs site"));
			expect(page.getAddress).toHaveBeenCalledWith(
				MockWorkspace.id,
				expect.objectContaining({
					agent_name: agentName,
					preview_slug: "preview--3000",
					url_path: "/docs",
				}),
			);
			return { frame, user: page.user, sandbox };
		};

		it("keeps a restored preview from another agent restricted", async () => {
			const { user } = await renderRestoredPreview(
				MockWorkspaceAgentOutdated.name,
			);
			for (const button of screen.queryAllByRole("button", {
				name: "Allow dialogs and downloads",
			})) {
				await user.click(button);
			}
			expect(getPersistedRightPanelTabs(mockPreviewChat.id)).toEqual([
				expect.objectContaining({ id: "preview-docs", autoOpened: true }),
			]);
			expect(previewFrame("Docs site").getAttribute("sandbox")).toBe(
				MockPreviewAddressResponse.sandbox,
			);
		});

		it("lets the user allow dialogs and downloads on a restored preview without a transcript row", async () => {
			const { frame, user, sandbox } = await renderRestoredPreview(
				MockWorkspaceAgent.name,
			);
			await user.click(
				screen.getByRole("button", { name: "Allow dialogs and downloads" }),
			);
			await waitFor(() => expect(previewFrame("Docs site")).not.toBe(frame));
			expect(previewFrame("Docs site").getAttribute("sandbox")).toBe(sandbox);
			const tabs = getPersistedRightPanelTabs(mockPreviewChat.id);
			expect(tabs.map((tab) => tab.id)).toEqual(["preview-docs"]);
			expect(tabs[0]).not.toMatchObject({ autoOpened: true });
		});
	});
});
