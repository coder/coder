import { composeStories } from "@storybook/react-vite";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
	type InfiniteData,
	InfiniteQueryObserver,
	type QueryClient,
	QueryObserver,
	useQuery,
} from "react-query";
import { useOutletContext, useParams } from "react-router";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	onTestFinished,
	vi,
} from "vitest";
import { API } from "#/api/api";
import * as browserStreamsModule from "#/api/browserStreams";
import {
	type ChatListInput,
	chat as chatById,
	chatDiffContents,
	chatEntityKey,
	chatListFamilyKey,
	infiniteChats,
} from "#/api/queries/chats";
import type {
	Chat,
	ChatDiffStatus,
	ChatWatchEvent,
	ChatWatchEventKind,
	WorkspaceBuild,
} from "#/api/typesGenerated";
import { MockChat, MockChatDiffStatus } from "#/testHelpers/chatEntities";
import {
	MockChatModel,
	MockChatModelProviderDescriptor,
	MockDefaultChatModel,
	MockUnsetUserChatPersonalModelOverrides,
} from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockChatProject,
	MockChatProjectSummary,
	MockDefaultOrganization,
	MockEntitlements,
	MockOrganization2,
	MockUserMember,
	MockUserOwner,
	MockUserPreferenceSettings,
	MockWorkspace,
	MockWorkspaceBuildDelete,
	MockWorkspaceQuota,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import {
	createMockWebSocket,
	type MockWebSocketServer,
} from "#/testHelpers/websockets";
import {
	belowMdViewportMediaQuery,
	mobileViewportMediaQuery,
} from "#/utils/mobile";
import { OneWayWebSocket } from "#/utils/OneWayWebSocket";
import AgentAutomationsPage from "./AgentAutomationsPage/AgentAutomationsPage";
import AgentCreateAutomationPage from "./AgentCreateAutomationPage/AgentCreateAutomationPage";
import AgentCreatePage from "./AgentCreatePage/AgentCreatePage";
import AgentsPageLayout, {
	type AgentsPageOutletContext,
} from "./AgentsPageLayout";
import * as stories from "./AgentsPageLayout.stories";
import { emptyInputStorageKey } from "./components/AgentCreateForm";
import { AgentPageHeader } from "./components/AgentPageHeader";
import { ChatTopBar } from "./components/ChatTopBar";
import ProjectsPage from "./ProjectsPage/ProjectsPage";
import { DEFAULT_AGENT_SIDEBAR_FILTERS } from "./utils/agentSidebarFilters";

const ChatPage = () => {
	const { agentId = "" } = useParams();
	const { data: chat } = useQuery(chatById(agentId));
	return (
		<ChatTopBar
			key={agentId}
			chat={chat}
			panel={{ showSidebarPanel: false, onToggleSidebar: vi.fn() }}
		/>
	);
};

const renderLayout = (
	route = "/agents",
	projectPage: React.ReactNode = null,
	indexPage: React.ReactNode = null,
) =>
	renderWithAuth(<AgentsPageLayout />, {
		path: "/agents",
		route,
		children: [
			{ index: true, element: indexPage },
			{ path: "projects", element: projectPage },
			{ path: "projects/:projectId", element: projectPage },
			{ path: "settings", element: <AgentPageHeader /> },
			{ path: ":agentId", element: <ChatPage /> },
		],
		extraRoutes: [{ path: "/workspaces", element: null }],
	});

const stubMobileViewport = (isMobile = true) => {
	vi.stubGlobal(
		"matchMedia",
		(query: string) =>
			({
				matches:
					isMobile &&
					(query === mobileViewportMediaQuery ||
						query === belowMdViewportMediaQuery),
				media: query,
				onchange: null,
				addListener: () => {},
				removeListener: () => {},
				addEventListener: () => {},
				removeEventListener: () => {},
				dispatchEvent: () => true,
			}) satisfies MediaQueryList,
	);
	onTestFinished(() => vi.unstubAllGlobals());
};

const mockNewChatPageAPIs = () => {
	vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
	vi.spyOn(API.experimental, "getChatProjects").mockResolvedValue([]);
	vi.spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue([]);
	vi.spyOn(API, "getInboxNotifications").mockResolvedValue({
		notifications: [],
		unread_count: 0,
	});
	vi.mocked(API.experimental.getChatModels).mockResolvedValue({
		models: [MockDefaultChatModel],
		providers: [MockChatModelProviderDescriptor],
		unsupported_providers: [],
	});
	vi.spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([]);
	vi.spyOn(API, "getAIProviders").mockResolvedValue([]);
	vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
		MockUserPreferenceSettings,
	);
};

const mockChatWatchSocket = () => {
	let chatWatchServer: MockWebSocketServer | undefined;
	vi.spyOn(browserStreamsModule, "watchChats").mockImplementation(
		() =>
			new OneWayWebSocket<ChatWatchEvent>({
				apiRoute: "/api/v2/chats/watch",
				websocketInit: (url, protocol) => {
					const [socket, server] = createMockWebSocket(url, protocol);
					chatWatchServer = server;
					return socket;
				},
			}),
	);
	return (event: ChatWatchEvent) => {
		if (!chatWatchServer)
			throw new Error("Chat watch connection was not opened");
		act(() =>
			chatWatchServer?.publishMessage(
				new MessageEvent("message", { data: JSON.stringify(event) }),
			),
		);
	};
};

beforeEach(() => {
	vi.spyOn(API, "getWorkspaceQuota").mockResolvedValue(MockWorkspaceQuota);
	vi.spyOn(API.experimental, "getChatModels").mockResolvedValue([]);
	vi.spyOn(
		API.experimental,
		"getUserChatPersonalModelOverrides",
	).mockResolvedValue(MockUnsetUserChatPersonalModelOverrides);
});

afterEach(() => {
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	localStorage.clear();
});

describe("AgentsPageLayout New chat", () => {
	it("hands focus from the proxy to the composer during mobile New navigation", async () => {
		stubMobileViewport();
		mockNewChatPageAPIs();
		const user = userEvent.setup();

		const { router } = renderLayout("/agents", null, <AgentCreatePage />);
		const newButton = await screen.findByRole("button", { name: "New" });
		const proxy = screen.getByTestId("new-chat-focus-proxy");
		const focusOrder: string[] = [];
		const trackFocus = (event: FocusEvent) => {
			if (event.target === proxy) {
				focusOrder.push("proxy");
			} else if (
				event.target instanceof HTMLElement &&
				event.target.getAttribute("aria-label") === "Chat message"
			) {
				focusOrder.push("composer");
			}
		};
		const unsubscribe = router.subscribe((state) => {
			if (state.location.search === "?new=1") {
				focusOrder.push("navigation");
			}
		});
		document.addEventListener("focusin", trackFocus);
		try {
			await user.click(newButton);
			await waitFor(() => expect(router.state.location.search).toBe("?new=1"));
			await waitFor(() =>
				expect(
					screen.getByRole("textbox", { name: "Chat message" }),
				).toHaveFocus(),
			);

			expect(proxy).not.toHaveFocus();
			expect(focusOrder).toEqual(["proxy", "navigation", "composer"]);

			await act(async () => {
				await router.navigate(-1);
			});
			await waitFor(() => expect(router.state.location.search).toBe(""));
			focusOrder.length = 0;
			const keyboardNewButton = await screen.findByRole("button", {
				name: "New",
			});
			act(() => keyboardNewButton.focus());
			await user.keyboard("{Enter}");
			await waitFor(() => expect(router.state.location.search).toBe("?new=1"));
			await waitFor(() =>
				expect(
					screen.getByRole("textbox", { name: "Chat message" }),
				).toHaveFocus(),
			);
			expect(focusOrder).toEqual(["navigation", "composer"]);
		} finally {
			document.removeEventListener("focusin", trackFocus);
			unsubscribe();
		}

		await act(async () => {
			await router.navigate(-1);
		});
		await waitFor(() => expect(router.state.location.search).toBe(""));
		expect(router.state.location.pathname).toBe("/agents");
	});

	it("starts the mobile project FAB in the same project", async () => {
		stubMobileViewport();
		mockNewChatPageAPIs();
		vi.mocked(API.experimental.getChatProjects).mockResolvedValue([
			MockChatProject,
		]);
		const user = userEvent.setup();
		const { router } = renderLayout(
			`/agents/projects/${MockChatProject.id}`,
			<AgentCreatePage />,
		);
		const focusOrder: string[] = [];
		const trackFocus = (event: FocusEvent) => {
			if (
				event.target instanceof HTMLElement &&
				event.target.getAttribute("data-testid") === "new-chat-focus-proxy"
			) {
				focusOrder.push("proxy");
			} else if (
				event.target instanceof HTMLElement &&
				event.target.getAttribute("aria-label") === "Chat message"
			) {
				focusOrder.push("composer");
			}
		};
		const unsubscribe = router.subscribe((state) => {
			if (state.location.search === "?new=1") {
				focusOrder.push("navigation");
			}
		});
		document.addEventListener("focusin", trackFocus);
		try {
			await user.click(await screen.findByRole("button", { name: "New" }));

			await waitFor(() => {
				expect(router.state.location.pathname).toBe(
					`/agents/projects/${MockChatProject.id}`,
				);
				expect(router.state.location.search).toBe("?new=1");
			});
			await waitFor(() =>
				expect(
					screen.getByRole("textbox", { name: "Chat message" }),
				).toHaveFocus(),
			);
			expect(focusOrder).toEqual(["proxy", "navigation", "composer"]);
		} finally {
			document.removeEventListener("focusin", trackFocus);
			unsubscribe();
		}
	});

	it("focuses the proxy from StartNewChatButton before navigating", async () => {
		stubMobileViewport();
		mockNewChatPageAPIs();
		const user = userEvent.setup();
		const { router } = renderLayout(
			"/agents/settings",
			null,
			<AgentCreatePage />,
		);
		const newChatLink = await screen.findByRole("link", {
			name: "Start a new chat",
		});
		const proxy = screen.getByTestId("new-chat-focus-proxy");
		let searchAtProxyFocus: string | undefined;
		proxy.addEventListener("focus", () => {
			searchAtProxyFocus = router.state.location.search;
		});

		await user.click(newChatLink);
		await waitFor(() => expect(router.state.location.search).toBe("?new=1"));
		await waitFor(() =>
			expect(
				screen.getByRole("textbox", { name: "Chat message" }),
			).toHaveFocus(),
		);

		expect(searchAtProxyFocus).toBe("");
		expect(proxy).not.toHaveFocus();
	});

	it("does not focus the proxy on desktop pointer activation", async () => {
		stubMobileViewport(false);
		mockNewChatPageAPIs();
		const user = userEvent.setup();
		const { router } = renderLayout("/agents", null, <AgentCreatePage />);
		let proxyWasFocused = false;
		const trackFocus = (event: FocusEvent) => {
			if (
				event.target instanceof HTMLElement &&
				event.target.getAttribute("data-testid") === "new-chat-focus-proxy"
			) {
				proxyWasFocused = true;
			}
		};
		document.addEventListener("focusin", trackFocus);
		try {
			await user.click(await screen.findByRole("button", { name: "New" }));
			await waitFor(() => expect(router.state.location.search).toBe("?new=1"));
			expect(proxyWasFocused).toBe(false);
			expect(
				screen.getByRole("textbox", { name: "Chat message" }),
			).not.toHaveFocus();
		} finally {
			document.removeEventListener("focusin", trackFocus);
		}
	});

	it("clears the saved draft from the floating New button", async () => {
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
		localStorage.setItem(emptyInputStorageKey, "draft the user typed earlier");
		const user = userEvent.setup();

		const { router } = renderLayout();
		const initialLocationKey = router.state.location.key;
		await user.click(await screen.findByRole("button", { name: "New" }));

		await waitFor(() => {
			expect(localStorage.getItem(emptyInputStorageKey)).toBeNull();
			expect(router.state.location.key).not.toBe(initialLocationKey);
		});
	});
	// A prompt link always replaces the draft in the composer, so New chat
	// keeps it. A debug link can fall back to the draft-backed composer, so
	// New chat clears the draft as it does on a plain composer.
	it.each([
		["prompt", { prompt: "hi" }, "draft the user typed earlier"],
		["debug", { debugWorkspaceBuildId: "build-id" }, null],
	])(
		"handles the saved draft on New chat after a %s link",
		async (_, linkState, expectedDraft) => {
			vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
			localStorage.setItem(
				emptyInputStorageKey,
				"draft the user typed earlier",
			);
			const user = userEvent.setup();

			const { router } = renderLayout();
			// AgentCreatePage leaves a deep link's value in history state.
			await router.navigate("/agents", { state: linkState });
			await user.click(await screen.findByRole("button", { name: "New" }));

			await waitFor(() => expect(router.state.location.state).toBeNull());
			expect(localStorage.getItem(emptyInputStorageKey)).toBe(expectedDraft);
		},
	);

	it.each([
		{ route: "/agents/chat-1", linkName: "New chat" },
		{ route: "/agents/projects/project-1", linkName: "New chat" },
	])(
		"keeps the plain composer's draft when leaving $route",
		async ({ route, linkName }) => {
			vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
			localStorage.setItem(
				emptyInputStorageKey,
				"draft the user typed earlier",
			);
			const user = userEvent.setup();

			const { router } = renderLayout(route);
			await user.click(await screen.findByRole("link", { name: linkName }));

			await waitFor(() =>
				expect(router.state.location.pathname).toBe("/agents"),
			);
			expect(localStorage.getItem(emptyInputStorageKey)).toBe(
				"draft the user typed earlier",
			);
		},
	);
});

it("opens automations from mobile actions and returns to the filtered chat list", async () => {
	stubMobileViewport();
	vi.spyOn(API, "getExperiments").mockResolvedValue(["chat-automations"]);
	vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
	vi.spyOn(API.experimental, "getChatProjects").mockResolvedValue([]);
	vi.spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue([]);
	vi.spyOn(API.experimental, "getChatAutomations").mockResolvedValue([]);
	const user = userEvent.setup();
	const { router } = renderWithAuth(<AgentsPageLayout />, {
		path: "/agents",
		route: "/agents?archived=archived",
		children: [
			{ index: true, element: <AgentPageHeader /> },
			{ path: "automations", element: <AgentAutomationsPage /> },
			{ path: "automations/new", element: <AgentCreateAutomationPage /> },
		],
	});
	const agentsMainPanel = await screen.findByTestId("agents-main-panel");
	await user.click(
		within(agentsMainPanel).getByRole("button", {
			name: "Agents navigation",
		}),
	);
	const automationsLink = await screen.findByRole("menuitem", {
		name: "Automations",
	});
	act(() => automationsLink.focus());
	await user.keyboard("{Enter}");
	await waitFor(() =>
		expect(router.state.location.pathname).toBe("/agents/automations"),
	);
	await waitFor(() =>
		expect(screen.getByRole("region", { name: "Automations" })).toHaveFocus(),
	);
	expect(document.title).toBe("Automations - Agents - Coder");
	await user.click(screen.getByRole("link", { name: "Create automation" }));
	await waitFor(() =>
		expect(router.state.location.pathname).toBe("/agents/automations/new"),
	);
	await user.click(
		await screen.findByRole("link", { name: "Automations", current: false }),
	);
	await waitFor(() =>
		expect(router.state.location.pathname).toBe("/agents/automations"),
	);
	await user.click(await screen.findByRole("link", { name: "Back" }));
	await waitFor(() => expect(router.state.location.pathname).toBe("/agents"));
	await waitFor(() => expect(document.title).toBe("Agents - Coder"));
	expect(router.state.location.search).toBe("?archived=archived");
});

it("signs out from the mobile header user menu", async () => {
	stubMobileViewport();
	vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
	vi.spyOn(API.experimental, "getChatProjects").mockResolvedValue([]);
	vi.spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue([]);
	const logout = vi.spyOn(API, "logout").mockResolvedValue();
	const user = userEvent.setup();
	renderWithAuth(<AgentsPageLayout />, {
		path: "/agents",
		route: "/agents",
		children: [{ index: true, element: <AgentPageHeader /> }],
	});
	await user.click(await screen.findByRole("button", { name: /User menu/ }));
	await user.click(await screen.findByRole("menuitem", { name: "Sign out" }));
	await waitFor(() => expect(logout).toHaveBeenCalledTimes(1));
});

describe("AgentsPageLayout project pages", () => {
	it.each([
		["a project page", "/agents/projects/project-1", AgentCreatePage],
		["the Projects page", "/agents/projects", ProjectsPage],
	])(
		"links back from %s to the chat list, keeping the sidebar filters",
		async (_, pathname, Page) => {
			vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
			vi.spyOn(API.experimental, "getChatProjects").mockResolvedValue([]);
			vi.spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue(
				[],
			);
			const user = userEvent.setup();

			const { router } = renderLayout(
				`${pathname}?archived=archived`,
				<Page />,
			);
			await user.click(await screen.findByRole("link", { name: "Back" }));

			await waitFor(() =>
				expect(router.state.location.pathname).toBe("/agents"),
			);
			expect(router.state.location.search).toBe("?archived=archived");
		},
	);
});

describe("AgentsPageLayout chat watch reconnect", () => {
	it("refetches the open chat, its diff contents and project summaries when the chat watch socket opens", async () => {
		let chatWatchServer: MockWebSocketServer | undefined;
		vi.spyOn(browserStreamsModule, "watchChats").mockImplementation(
			() =>
				new OneWayWebSocket<ChatWatchEvent>({
					apiRoute: "/api/v2/chats/watch",
					websocketInit: (url, protocol) => {
						const [socket, server] = createMockWebSocket(url, protocol);
						chatWatchServer = server;
						return socket;
					},
				}),
		);
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([MockChat]);
		const getChat = vi
			.spyOn(API.experimental, "getChat")
			.mockResolvedValue(MockChat);
		const getChatDiffContents = vi
			.spyOn(API.experimental, "getChatDiffContents")
			.mockResolvedValue({ chat_id: MockChat.id });
		const getSummaries = vi
			.spyOn(API.experimental, "getChatProjectSummaries")
			.mockResolvedValue([]);

		const { queryClient } = renderLayout(`/agents/${MockChat.id}`);
		// Stands in for an open diff panel, which this page does not
		// render.
		const diffObserver = new QueryObserver(
			queryClient,
			chatDiffContents(MockChat.id),
		);
		const unsubscribe = diffObserver.subscribe(() => {});
		try {
			await waitFor(() => expect(getChat).toHaveBeenCalledTimes(1));
			// Wait for the first diff request so the reconnect's refetch
			// cannot be deduplicated into it.
			await waitFor(() => expect(getChatDiffContents).toHaveBeenCalledTimes(1));
			await waitFor(() => expect(chatWatchServer).toBeDefined());
			// Opening the chat refreshes the summaries once, after a debounce.
			await waitFor(() => expect(getSummaries).toHaveBeenCalledTimes(2), {
				timeout: 3000,
			});

			// Events missed while disconnected are only recovered by a
			// refetch, so every (re)connect must refetch the open chat,
			// its diff contents and the project summaries.
			act(() => chatWatchServer?.publishOpen(new Event("open")));
			await waitFor(() => expect(getChat).toHaveBeenCalledTimes(2));
			expect(getChat.mock.lastCall?.[0]).toBe(MockChat.id);
			await waitFor(() => expect(getChatDiffContents).toHaveBeenCalledTimes(2));
			expect(getChatDiffContents.mock.lastCall?.[0]).toBe(MockChat.id);
			await waitFor(() => expect(getSummaries).toHaveBeenCalledTimes(3));
		} finally {
			unsubscribe();
		}
	});
});

describe("AgentsPageLayout diff status events", () => {
	const mockMergedDiffStatus: ChatDiffStatus = {
		...MockChatDiffStatus,
		pull_request_state: "merged",
	};
	const mockChatWithOpenPR: Chat = {
		...MockChat,
		diff_status: MockChatDiffStatus,
		diff_statuses: [MockChatDiffStatus],
	};
	const mockPullRequestMergedEvent: ChatWatchEvent = {
		kind: "diff_status_change",
		chat: { ...MockChat, diff_status: mockMergedDiffStatus },
		changed_diff_status: {
			ref: {
				remote_origin: MockChatDiffStatus.remote_origin ?? "",
				git_branch: MockChatDiffStatus.git_branch ?? "",
			},
			status: mockMergedDiffStatus,
		},
	};
	const unfiltered: ChatListInput = {
		sources: DEFAULT_AGENT_SIDEBAR_FILTERS.sources,
		excludeOwnProjectChats: true,
	};
	const openPRsOnly: ChatListInput = { ...unfiltered, prStatuses: ["open"] };
	let publishChatWatchEvent: (event: ChatWatchEvent) => void;

	beforeEach(() => {
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([
			mockChatWithOpenPR,
		]);
		publishChatWatchEvent = mockChatWatchSocket();
	});

	const listedPullRequestState = (
		queryClient: QueryClient,
		input: ChatListInput,
	) =>
		queryClient
			.getQueryData<InfiniteData<Chat[]>>(infiniteChats(input).queryKey)
			?.pages.flat()[0]?.diff_status?.pull_request_state;

	it("updates the listed chat without refetching the list when no PR status filter is set", async () => {
		const { queryClient } = renderLayout();
		await waitFor(() =>
			expect(listedPullRequestState(queryClient, unfiltered)).toBe("open"),
		);
		const listRequests = vi.mocked(API.experimental.getChats).mock.calls.length;

		publishChatWatchEvent(mockPullRequestMergedEvent);

		expect(listedPullRequestState(queryClient, unfiltered)).toBe("merged");
		// A refetch would start in the same tick as the event.
		await act(async () => {});
		expect(API.experimental.getChats).toHaveBeenCalledTimes(listRequests);
	});

	it("refetches the list when a PR status filter is selected after mount", async () => {
		const { queryClient, router } = renderLayout();
		// Mount unfiltered first, so the watch handler predates the filter.
		await waitFor(() =>
			expect(listedPullRequestState(queryClient, unfiltered)).toBe("open"),
		);
		await act(() => router.navigate("/agents?pr_status=open"));
		await waitFor(() =>
			expect(listedPullRequestState(queryClient, openPRsOnly)).toBe("open"),
		);

		// The merged chat no longer matches the filter.
		vi.mocked(API.experimental.getChats).mockResolvedValue([]);
		publishChatWatchEvent(mockPullRequestMergedEvent);

		await waitFor(() =>
			expect(
				queryClient.getQueryData<InfiniteData<Chat[]>>(
					infiniteChats(openPRsOnly).queryKey,
				)?.pages,
			).toEqual([[]]),
		);
	});
});

describe("AgentsPageLayout manual read state", () => {
	it("keeps a pending toggle scoped to its chat after the row remounts", async () => {
		const user = userEvent.setup();
		let chats: Chat[] = [
			{ ...MockChat, id: "read-alpha", title: "Alpha agent", has_unread: true },
			{ ...MockChat, id: "read-beta", title: "Beta agent", has_unread: true },
		];
		vi.spyOn(API.experimental, "getChats").mockImplementation(
			async () => chats,
		);
		const pendingUpdate = createDeferred<undefined>();
		const pendingBeta = createDeferred<undefined>();
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockImplementation(async (id, request) => {
				if (id === "read-alpha" && request.read) {
					await pendingUpdate.promise;
				} else if (id === "read-beta") {
					await pendingBeta.promise;
				}
				chats = chats.map((chat) =>
					chat.id === id ? { ...chat, has_unread: !request.read } : chat,
				);
			});
		const { router, queryClient } = renderLayout();
		queryClient.setQueryDefaults(chatListFamilyKey, {
			gcTime: Number.POSITIVE_INFINITY,
			staleTime: Number.POSITIVE_INFINITY,
		});
		const unreadList = new InfiniteQueryObserver(queryClient, {
			...infiniteChats({
				chatStatus: "unread",
				sources: ["created_by_me"],
				excludeOwnProjectChats: true,
			}),
			enabled: false,
		});
		const unsubscribe = unreadList.subscribe(() => {});
		const openActions = async (title: string) => {
			await user.click(
				await screen.findByRole("button", {
					name: `Open actions for ${title}`,
				}),
			);
		};

		try {
			await screen.findByRole("button", {
				name: "Open actions for Alpha agent",
			});
			await act(() => router.navigate("/agents?unread=true"));
			await openActions("Alpha agent");
			await user.click(
				await screen.findByRole("menuitem", { name: "Mark as read" }),
			);
			await waitFor(() => {
				expect(update).toHaveBeenCalledWith("read-alpha", { read: true });
				expect(
					unreadList
						.getCurrentResult()
						.data?.pages.flat()
						.map((chat) => chat.id),
				).toEqual(["read-beta"]);
			});
			await act(() => router.navigate("/agents"));
			await openActions("Alpha agent");
			await user.click(
				await screen.findByRole("menuitem", { name: "Mark as unread" }),
			);
			expect(update).toHaveBeenCalledTimes(1);
			await user.keyboard("{Escape}");
			await openActions("Beta agent");
			await user.click(
				await screen.findByRole("menuitem", { name: "Mark as read" }),
			);
			await waitFor(() =>
				expect(update).toHaveBeenCalledWith("read-beta", { read: true }),
			);
			pendingUpdate.resolve(undefined);
			await waitFor(() => expect(queryClient.isMutating()).toBe(1));
			expect(
				queryClient
					.getQueryData<InfiniteData<Chat[]>>(
						infiniteChats({
							sources: ["created_by_me"],
							excludeOwnProjectChats: true,
						}).queryKey,
					)
					?.pages.flat()
					.find((chat) => chat.id === "read-beta")?.has_unread,
			).toBe(false);
			await openActions("Alpha agent");
			await user.click(
				await screen.findByRole("menuitem", { name: "Mark as unread" }),
			);
			await waitFor(() => expect(update).toHaveBeenCalledTimes(3));
		} finally {
			pendingUpdate.resolve(undefined);
			pendingBeta.resolve(undefined);
			unsubscribe();
			await waitFor(() => expect(queryClient.isMutating()).toBe(0));
		}
	});
});

describe("AgentsPageLayout archive state", () => {
	it.each([
		{ surface: "sidebar", succeeds: true },
		{ surface: "top bar", succeeds: true },
		{ surface: "sidebar", succeeds: false },
		{ surface: "top bar", succeeds: false },
	])(
		"$surface clears chat errors only on archive success ($succeeds)",
		async ({ surface, succeeds }) => {
			const user = userEvent.setup();
			const error = { message: "Agent failed", kind: "generic" as const };
			const readError = vi.fn();
			const ChatRoute = () => {
				const { chatErrorReasons, setChatErrorReason } =
					useOutletContext<AgentsPageOutletContext>();
				return (
					<>
						<button
							type="button"
							onClick={() => setChatErrorReason(MockChat.id, error)}
						>
							Set error
						</button>
						<button
							type="button"
							onClick={() => readError(chatErrorReasons[MockChat.id])}
						>
							Read error
						</button>
						<ChatTopBar
							chat={MockChat}
							panel={{ showSidebarPanel: false, onToggleSidebar: vi.fn() }}
						/>
					</>
				);
			};
			vi.spyOn(API.experimental, "getChats").mockResolvedValue([MockChat]);
			const update = vi.spyOn(API.experimental, "updateChat");
			if (succeeds) {
				update.mockResolvedValue(undefined);
			} else {
				update.mockRejectedValue(new Error("Archive rejected"));
			}
			const { queryClient } = renderWithAuth(<AgentsPageLayout />, {
				path: "/agents",
				route: `/agents/${MockChat.id}`,
				children: [{ path: ":agentId", element: <ChatRoute /> }],
			});
			await user.click(
				await screen.findByRole("button", { name: "Set error" }),
			);
			await user.click(screen.getByRole("button", { name: "Read error" }));
			expect(readError).toHaveBeenLastCalledWith(error);
			await user.click(
				await screen.findByRole("button", {
					name:
						surface === "sidebar"
							? `Open actions for ${MockChat.title}`
							: "Open agent actions",
				}),
			);
			await user.click(
				await screen.findByRole("menuitem", { name: "Archive agent" }),
			);
			await waitFor(() => {
				expect(update).toHaveBeenCalledWith(MockChat.id, { archived: true });
				expect(queryClient.isMutating()).toBe(0);
			});
			await user.click(screen.getByRole("button", { name: "Read error" }));
			expect(readError).toHaveBeenLastCalledWith(succeeds ? undefined : error);
		},
	);

	it.each([
		{ action: "Archive agent", archived: false },
		{ action: "Unarchive agent", archived: true },
	])("$action does not block another chat", async ({ action, archived }) => {
		const user = userEvent.setup();
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([
			{ ...MockChat, id: "chat-alpha", title: "Alpha agent", archived },
			{ ...MockChat, id: "chat-beta", title: "Beta agent", archived },
		]);
		const pendingUpdate = createDeferred<undefined>();
		vi.spyOn(API.experimental, "updateChat").mockReturnValue(
			pendingUpdate.promise,
		);
		const { queryClient } = renderLayout(
			archived ? "/agents?archived=archived" : "/agents",
		);

		try {
			for (const [id, title] of [
				["chat-alpha", "Alpha agent"],
				["chat-beta", "Beta agent"],
			]) {
				await user.click(
					await screen.findByRole("button", {
						name: `Open actions for ${title}`,
					}),
				);
				await user.click(await screen.findByRole("menuitem", { name: action }));
				await waitFor(() => {
					expect(API.experimental.updateChat).toHaveBeenCalledWith(id, {
						archived: !archived,
					});
				});
			}
		} finally {
			pendingUpdate.resolve(undefined);
			await waitFor(() => expect(queryClient.isMutating()).toBe(0));
		}
	});
});

describe("AgentsPageLayout archive and delete", () => {
	it.each(["sidebar", "top bar"])(
		"shares pending archive state from the %s with the other surface",
		async (surface) => {
			const user = userEvent.setup();
			const chat = {
				...MockChat,
				title: "Archive target",
				workspace_id: MockWorkspace.id,
			};
			vi.spyOn(API.experimental, "getChats").mockResolvedValue([chat]);
			vi.spyOn(API, "getWorkspace").mockResolvedValue({
				...MockWorkspace,
				created_at: chat.created_at,
			});
			vi.spyOn(API, "getWorkspaceBuilds").mockResolvedValue([]);
			vi.spyOn(API, "deleteWorkspace").mockResolvedValue(
				MockWorkspaceBuildDelete,
			);
			const pendingUpdate = createDeferred<undefined>();
			vi.spyOn(API.experimental, "updateChat").mockReturnValue(
				pendingUpdate.promise,
			);
			const { queryClient } = renderWithAuth(<AgentsPageLayout />, {
				path: "/agents",
				route: `/agents/${chat.id}`,
				children: [
					{
						path: ":agentId",
						element: (
							<ChatTopBar
								chat={chat}
								panel={{ showSidebarPanel: false, onToggleSidebar: vi.fn() }}
							/>
						),
					},
				],
			});
			const sidebarTrigger = `Open actions for ${chat.title}`;
			const topBarTrigger = "Open agent actions";
			try {
				await user.click(
					await screen.findByRole("button", {
						name: surface === "sidebar" ? sidebarTrigger : topBarTrigger,
					}),
				);
				await user.click(
					await screen.findByRole("menuitem", {
						name: "Archive & delete workspace",
					}),
				);
				await waitFor(() =>
					expect(API.experimental.updateChat).toHaveBeenCalledTimes(1),
				);
				if (surface === "sidebar") {
					await user.click(
						await screen.findByRole("button", { name: topBarTrigger }),
					);
				} else {
					await user.pointer({
						target: await screen.findByRole("link", {
							name: /^Archive target/,
						}),
						keys: "[MouseRight]",
					});
				}
				await user.click(
					await screen.findByRole("menuitem", { name: "Archive agent" }),
				);
				expect(API.experimental.updateChat).toHaveBeenCalledTimes(1);
				await user.keyboard("{Escape}");
			} finally {
				pendingUpdate.resolve(undefined);
				await waitFor(() => expect(queryClient.isMutating()).toBe(0));
			}
		},
	);

	const chat = {
		...MockChat,
		id: "chat-alpha",
		title: "Alpha agent",
		workspace_id: "ws-alpha",
	};
	const otherChat = {
		...MockChat,
		id: "chat-beta",
		title: "Beta agent",
		workspace_id: "ws-beta",
	};
	const childChat = {
		...MockChat,
		id: "chat-child",
		parent_chat_id: chat.id,
		root_chat_id: chat.id,
	};
	let publishChatWatchEvent: (event: ChatWatchEvent) => void;

	beforeEach(() => {
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([chat, otherChat]);
		vi.spyOn(API.experimental, "getChat").mockImplementation(async (chatId) => {
			const result = [chat, otherChat, childChat].find(
				(chat) => chat.id === chatId,
			);
			if (!result) throw new Error(`Unexpected chat: ${chatId}`);
			return result;
		});
		vi.spyOn(API.experimental, "updateChat").mockResolvedValue(undefined);
		vi.spyOn(API, "checkAuthorization").mockResolvedValue({
			canShareChat: false,
		});
		vi.spyOn(API, "getWorkspace").mockImplementation(async (workspaceId) => ({
			...MockWorkspace,
			id: workspaceId,
			created_at: chat.created_at,
		}));
		vi.spyOn(API, "getWorkspaceBuilds").mockResolvedValue([]);
		vi.spyOn(API, "deleteWorkspace").mockResolvedValue(
			MockWorkspaceBuildDelete,
		);
		publishChatWatchEvent = mockChatWatchSocket();
	});

	it.each(["sidebar", "top bar"] as const)(
		"keeps archive and delete pending for the same chat across surfaces when started in the %s",
		async (surface) => {
			const user = userEvent.setup({ delay: null });
			const pendingDelete = createDeferred<WorkspaceBuild>();
			vi.mocked(API.deleteWorkspace).mockImplementation((workspaceId) =>
				workspaceId === chat.workspace_id
					? pendingDelete.promise
					: Promise.resolve(MockWorkspaceBuildDelete),
			);
			const { queryClient } = renderLayout(`/agents/${chat.id}`);
			try {
				await user.click(
					await screen.findByRole("button", {
						name:
							surface === "sidebar"
								? "Open actions for Alpha agent"
								: "Open agent actions",
					}),
				);
				await user.click(
					await screen.findByRole("menuitem", {
						name: "Archive & delete workspace",
					}),
				);
				await waitFor(() =>
					expect(API.deleteWorkspace).toHaveBeenCalledWith(chat.workspace_id),
				);
				if (surface === "sidebar") {
					await user.click(
						await screen.findByRole("button", { name: "Open agent actions" }),
					);
				} else {
					await user.pointer({
						target: await screen.findByRole("link", { name: /Alpha agent/ }),
						keys: "[MouseRight]",
					});
				}
				const duplicateAction = screen.queryByRole("menuitem", {
					name: "Archive & delete workspace",
				});
				if (duplicateAction) await user.click(duplicateAction);
				const archiveAction = screen.queryByRole("menuitem", {
					name: "Archive",
				});
				if (archiveAction) await user.click(archiveAction);
				expect(API.experimental.updateChat).toHaveBeenCalledTimes(1);
				expect(API.deleteWorkspace).toHaveBeenCalledTimes(1);
				await user.keyboard("{Escape}");

				await user.click(
					await screen.findByRole("button", {
						name: "Open actions for Beta agent",
					}),
				);
				await user.click(
					await screen.findByRole("menuitem", {
						name: "Archive & delete workspace",
					}),
				);
				await waitFor(() =>
					expect(API.deleteWorkspace).toHaveBeenCalledWith(
						otherChat.workspace_id,
					),
				);
				expect(API.experimental.updateChat).toHaveBeenCalledTimes(2);
			} finally {
				await act(async () => pendingDelete.resolve(MockWorkspaceBuildDelete));
				await waitFor(() => expect(queryClient.isMutating()).toBe(0));
			}
		},
	);

	it("does not redirect a remounted layout when a prior deletion completes", async () => {
		const user = userEvent.setup();
		const pendingDelete = createDeferred<WorkspaceBuild>();
		vi.mocked(API.deleteWorkspace).mockReturnValue(pendingDelete.promise);
		const { router, queryClient } = renderLayout(`/agents/${chat.id}`);
		try {
			await user.click(
				await screen.findByRole("button", { name: "Open agent actions" }),
			);
			await user.click(
				await screen.findByRole("menuitem", {
					name: "Archive & delete workspace",
				}),
			);
			await waitFor(() =>
				expect(API.deleteWorkspace).toHaveBeenCalledWith(chat.workspace_id),
			);
			await act(async () => router.navigate("/workspaces"));
			await act(async () => router.navigate(`/agents/${chat.id}`));
			await act(async () => pendingDelete.resolve(MockWorkspaceBuildDelete));
			await waitFor(() => expect(queryClient.isMutating()).toBe(0));
			expect(router.state.location.pathname).toBe(`/agents/${chat.id}`);
		} finally {
			await act(async () => pendingDelete.resolve(MockWorkspaceBuildDelete));
			await waitFor(() => expect(queryClient.isMutating()).toBe(0));
		}
	});

	it("deletes two workspaces without waiting for the first", async () => {
		const user = userEvent.setup({ delay: null });
		const pendingDelete = createDeferred<WorkspaceBuild>();
		vi.mocked(API.deleteWorkspace).mockReturnValue(pendingDelete.promise);
		const { queryClient } = renderLayout();
		try {
			await user.click(
				await screen.findByRole("button", {
					name: "Open actions for Alpha agent",
				}),
			);
			await user.click(
				await screen.findByRole("menuitem", {
					name: "Archive & delete workspace",
				}),
			);
			await waitFor(
				() => {
					expect(API.deleteWorkspace).toHaveBeenCalledWith("ws-alpha");
				},
				{ timeout: 4000 },
			);
			await user.click(
				await screen.findByRole(
					"button",
					{ name: "Open actions for Beta agent" },
					{ timeout: 4000 },
				),
			);
			await user.click(
				await screen.findByRole("menuitem", {
					name: "Archive & delete workspace",
				}),
			);
			await waitFor(
				() => {
					expect(API.deleteWorkspace).toHaveBeenCalledWith("ws-beta");
				},
				{ timeout: 4000 },
			);
		} finally {
			await act(async () => pendingDelete.resolve(MockWorkspaceBuildDelete));
			await waitFor(() => expect(queryClient.isMutating()).toBe(0));
		}
	});

	describe.each(["top bar", "sidebar", "context menu"])(
		"from the %s",
		(surface) => {
			const clickArchiveAndDelete = async (
				user: ReturnType<typeof userEvent.setup>,
			) => {
				if (surface === "context menu") {
					await user.pointer({
						target: await screen.findByRole("link", { name: /Alpha agent/ }),
						keys: "[MouseRight]",
					});
				} else {
					await user.click(
						await screen.findByRole("button", {
							name:
								surface === "top bar"
									? "Open agent actions"
									: "Open actions for Alpha agent",
						}),
					);
				}
				await user.click(
					await screen.findByRole("menuitem", {
						name: "Archive & delete workspace",
					}),
				);
			};

			it("keeps confirmation open after menu selection and supports canceling and retrying", async () => {
				const user = userEvent.setup();
				vi.mocked(API.getWorkspace).mockResolvedValue({
					...MockWorkspace,
					id: chat.workspace_id,
					created_at: "2000-01-01T00:00:00.000Z",
				});
				renderLayout(`/agents/${chat.id}`);
				await clickArchiveAndDelete(user);
				await user.click(await screen.findByRole("button", { name: "Cancel" }));
				expect(API.experimental.updateChat).not.toHaveBeenCalled();
				expect(API.deleteWorkspace).not.toHaveBeenCalled();

				await clickArchiveAndDelete(user);
				await user.type(
					await screen.findByLabelText("Name of the workspace to delete"),
					MockWorkspace.name,
				);
				await user.click(screen.getByRole("button", { name: "Delete" }));
				await waitFor(() =>
					expect(API.deleteWorkspace).toHaveBeenCalledWith(chat.workspace_id),
				);
				expect(API.experimental.updateChat).toHaveBeenCalledExactlyOnceWith(
					chat.id,
					{ archived: true },
				);
			});

			it.each([
				{ name: "the archived chat", chatId: chat.id, expectedPath: "/agents" },
				{
					name: "an unrelated chat",
					chatId: otherChat.id,
					expectedPath: `/agents/${otherChat.id}`,
				},
				{
					name: "a subagent of the archived chat",
					chatId: childChat.id,
					expectedPath: "/agents",
				},
				{
					name: "another page",
					chatId: undefined,
					expectedPath: "/workspaces",
				},
			])(
				"respects the current route when viewing $name after deletion completes",
				async ({ chatId, expectedPath }) => {
					const user = userEvent.setup();
					const pendingDelete = createDeferred<WorkspaceBuild>();
					vi.mocked(API.deleteWorkspace).mockReturnValue(pendingDelete.promise);
					const { router, queryClient } = renderLayout(`/agents/${chat.id}`);
					try {
						await clickArchiveAndDelete(user);
						await waitFor(() =>
							expect(API.deleteWorkspace).toHaveBeenCalledWith(
								chat.workspace_id,
							),
						);

						// Archiving emits this event before the workspace deletion finishes,
						// removing the sidebar row that started the mutation.
						vi.mocked(API.experimental.getChats).mockResolvedValue([otherChat]);
						publishChatWatchEvent({
							kind: "deleted",
							chat: { ...chat, archived: true },
						});
						await waitFor(() =>
							expect(
								queryClient
									.getQueryData(
										infiniteChats({
											sources: DEFAULT_AGENT_SIDEBAR_FILTERS.sources,
											excludeOwnProjectChats: true,
										}).queryKey,
									)
									?.pages.flat(),
							).toEqual([otherChat]),
						);

						const destination = chatId ? `/agents/${chatId}` : "/workspaces";
						await act(async () => {
							await router.navigate(`${destination}?group_by=chat_status`);
						});
						if (chatId) {
							await waitFor(() =>
								expect(
									queryClient.getQueryData(chatEntityKey(chatId)),
								).toMatchObject({ id: chatId }),
							);
						}
						await act(async () =>
							pendingDelete.resolve(MockWorkspaceBuildDelete),
						);
						await waitFor(() => expect(queryClient.isMutating()).toBe(0));
						await waitFor(() =>
							expect(router.state.location.pathname).toBe(expectedPath),
						);
						expect(router.state.location.search).toBe("?group_by=chat_status");
					} finally {
						await act(async () =>
							pendingDelete.resolve(MockWorkspaceBuildDelete),
						);
						await waitFor(() => expect(queryClient.isMutating()).toBe(0));
					}
				},
			);

			it.each([404, 410])(
				"leaves the archived chat when workspace lookup returns %s",
				async (status) => {
					const user = userEvent.setup();
					vi.mocked(API.getWorkspace).mockRejectedValue({
						isAxiosError: true,
						response: { status },
					});
					const pendingArchive = createDeferred<undefined>();
					vi.mocked(API.experimental.updateChat).mockReturnValue(
						pendingArchive.promise,
					);
					const { router, queryClient } = renderLayout(`/agents/${chat.id}`);
					try {
						await clickArchiveAndDelete(user);
						await waitFor(() =>
							expect(API.experimental.updateChat).toHaveBeenCalledWith(
								chat.id,
								{
									archived: true,
								},
							),
						);
						expect(router.state.location.pathname).toBe(`/agents/${chat.id}`);

						await act(async () => pendingArchive.resolve(undefined));
						await waitFor(() => expect(queryClient.isMutating()).toBe(0));
						expect(API.deleteWorkspace).not.toHaveBeenCalled();
						await waitFor(() =>
							expect(router.state.location.pathname).toBe("/agents"),
						);
					} finally {
						await act(async () => pendingArchive.resolve(undefined));
						await waitFor(() => expect(queryClient.isMutating()).toBe(0));
					}
				},
			);

			it("does not leave a missing-workspace chat when archiving fails", async () => {
				const user = userEvent.setup();
				vi.mocked(API.getWorkspace).mockRejectedValue({
					isAxiosError: true,
					response: { status: 404 },
				});
				vi.mocked(API.experimental.updateChat).mockRejectedValue(
					new Error("Archive failed"),
				);
				const { router, queryClient } = renderLayout(`/agents/${chat.id}`);
				await clickArchiveAndDelete(user);
				await waitFor(() =>
					expect(API.experimental.updateChat).toHaveBeenCalledWith(chat.id, {
						archived: true,
					}),
				);
				await waitFor(() => expect(queryClient.isMutating()).toBe(0));
				expect(API.deleteWorkspace).not.toHaveBeenCalled();
				expect(router.state.location.pathname).toBe(`/agents/${chat.id}`);
			});
		},
	);
});

describe("AgentsPageLayout project moves", () => {
	const mockChatInProjectA: Chat = { ...MockChat, project_id: "project-a" };
	const mockChatInProjectB: Chat = { ...MockChat, project_id: "project-b" };
	const mockChatInProjectC: Chat = { ...MockChat, project_id: "project-c" };
	let publishChatWatchEvent: (event: ChatWatchEvent) => void;

	beforeEach(() => {
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([
			mockChatInProjectA,
		]);
		vi.spyOn(API.experimental, "getChat").mockResolvedValue(mockChatInProjectA);
		publishChatWatchEvent = mockChatWatchSocket();
	});

	const commitMove = (movedChat: Chat) => {
		vi.mocked(API.experimental.getChats).mockResolvedValue([movedChat]);
		vi.mocked(API.experimental.getChat).mockResolvedValue(movedChat);
	};

	const expectOpenChatProject = (queryClient: QueryClient, projectId: string) =>
		waitFor(() =>
			expect(
				queryClient.getQueryData(chatEntityKey(MockChat.id)),
			).toMatchObject({ project_id: projectId }),
		);

	it("ends on the committed project when move events arrive out of order", async () => {
		const { queryClient } = renderLayout(`/agents/${MockChat.id}`);
		await expectOpenChatProject(queryClient, "project-a");

		// Two quick moves committed project-b and then project-c, and this tab
		// receives their events in reverse order.
		commitMove(mockChatInProjectC);
		publishChatWatchEvent({ kind: "project_change", chat: mockChatInProjectC });
		publishChatWatchEvent({ kind: "project_change", chat: mockChatInProjectB });

		await expectOpenChatProject(queryClient, "project-c");
	});

	it("ends on the moved project when a move overtakes the open chat's first fetch", async () => {
		const firstFetch = createDeferred<Chat>();
		vi.mocked(API.experimental.getChat).mockReturnValueOnce(firstFetch.promise);
		const { queryClient } = renderLayout(`/agents/${MockChat.id}`);
		await waitFor(() =>
			expect(API.experimental.getChat).toHaveBeenCalledTimes(1),
		);

		commitMove(mockChatInProjectB);
		publishChatWatchEvent({ kind: "project_change", chat: mockChatInProjectB });
		// The first fetch read the chat before the move committed.
		await act(async () => firstFetch.resolve(mockChatInProjectA));

		await expectOpenChatProject(queryClient, "project-b");
	});

	it("ends on the moved project when a move overtakes the first chat list fetch", async () => {
		const firstFetch = createDeferred<Chat[]>();
		vi.mocked(API.experimental.getChats).mockReturnValueOnce(
			firstFetch.promise,
		);
		const { queryClient } = renderLayout();
		await waitFor(() =>
			expect(API.experimental.getChats).toHaveBeenCalledTimes(1),
		);

		commitMove(mockChatInProjectB);
		publishChatWatchEvent({ kind: "project_change", chat: mockChatInProjectB });
		// The first fetch read the list before the move committed.
		await act(async () => firstFetch.resolve([mockChatInProjectA]));

		await waitFor(() =>
			expect(
				queryClient
					.getQueryData<InfiniteData<Chat[]>>(
						infiniteChats({
							sources: DEFAULT_AGENT_SIDEBAR_FILTERS.sources,
							excludeOwnProjectChats: true,
						}).queryKey,
					)
					?.pages.flat(),
			).toEqual([mockChatInProjectB]),
		);
	});
});

describe("AgentsPageLayout project chats", () => {
	it("leaves the user's own project chats out of the sidebar's chat list", async () => {
		const getChats = vi
			.spyOn(API.experimental, "getChats")
			.mockResolvedValue([]);
		renderLayout();

		await waitFor(() => expect(getChats).toHaveBeenCalled());
		expect(getChats.mock.calls[0][0]).toMatchObject({
			exclude_own_project_chats: true,
		});
	});

	it.each([true, false])(
		"adds a new chat to the sidebar's chat list only outside the user's projects (project pinned: %s)",
		async (pinned) => {
			vi.spyOn(API.experimental, "getChats")
				.mockResolvedValueOnce([])
				// Keeps a refetch from replacing the cache this test reads.
				.mockReturnValue(new Promise(() => {}));
			const getSummaries = vi
				.spyOn(API.experimental, "getChatProjectSummaries")
				.mockResolvedValue([
					{ ...MockChatProjectSummary, pinned, pin_order: pinned ? 1 : 0 },
				]);
			const publishChatWatchEvent = mockChatWatchSocket();
			const { queryClient } = renderLayout();
			await waitFor(() => expect(getSummaries).toHaveBeenCalled());
			await waitFor(() =>
				expect(browserStreamsModule.watchChats).toHaveBeenCalled(),
			);
			const listedIds = () =>
				queryClient
					.getQueryData<InfiniteData<Chat[]>>(
						infiniteChats({
							sources: DEFAULT_AGENT_SIDEBAR_FILTERS.sources,
							excludeOwnProjectChats: true,
						}).queryKey,
					)
					?.pages.flat()
					.map((chat) => chat.id);
			await waitFor(() => expect(listedIds()).toEqual([]));

			publishChatWatchEvent({
				kind: "created",
				chat: {
					...MockChat,
					id: "project-chat",
					project_id: MockChatProject.id,
				},
			});
			publishChatWatchEvent({
				kind: "created",
				chat: { ...MockChat, id: "unfiled-chat", project_id: undefined },
			});
			publishChatWatchEvent({
				kind: "created",
				chat: {
					...MockChat,
					id: "shared-project-chat",
					owner_id: MockUserMember.id,
					project_id: MockChatProject.id,
				},
			});

			await waitFor(() =>
				expect(listedIds()).toEqual(["shared-project-chat", "unfiled-chat"]),
			);
		},
	);

	it.each([
		{ knownFrom: "its project folder", projectPinned: true },
		{ knownFrom: "its entity, with no folder", projectPinned: false },
	])(
		"does not archive the open chat while a subagent known from $knownFrom runs",
		async ({ projectPinned }) => {
			const user = userEvent.setup();
			const mockRunningSubagent: Chat = {
				...MockChat,
				id: "subagent",
				parent_chat_id: MockChat.id,
				status: "running",
			};
			const mockProjectChat: Chat = {
				...MockChat,
				project_id: MockChatProject.id,
				children: projectPinned ? [] : [mockRunningSubagent],
			};
			vi.spyOn(API.experimental, "getChat").mockResolvedValue(mockProjectChat);
			const getChats = vi
				.spyOn(API.experimental, "getChats")
				.mockImplementation(async (params) =>
					params?.project_id === MockChatProject.id
						? [{ ...mockProjectChat, children: [mockRunningSubagent] }]
						: [],
				);
			vi.spyOn(API.experimental, "getChatProjects").mockResolvedValue([
				MockChatProject,
			]);
			vi.spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue([
				{
					...MockChatProjectSummary,
					pinned: projectPinned,
					pin_order: projectPinned ? 1 : 0,
				},
			]);
			const updateChat = vi.spyOn(API.experimental, "updateChat");
			renderLayout(`/agents/${MockChat.id}`);
			if (projectPinned) {
				await waitFor(() =>
					expect(getChats).toHaveBeenCalledWith(
						expect.objectContaining({ project_id: MockChatProject.id }),
						expect.anything(),
					),
				);
			}

			await user.click(
				await screen.findByRole("button", { name: "Open agent actions" }),
			);
			const archive = await screen.findByRole("menuitem", {
				name: "Archive agent",
				description: "Interrupt or wait for the agent to finish first.",
			});
			await user.click(archive);
			expect(updateChat).not.toHaveBeenCalled();
		},
	);

	it.each<ChatWatchEventKind>(["status_change", "action_required"])(
		"refreshes project summaries on a %s event for a chat in a project",
		async (kind) => {
			vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
			const getSummaries = vi
				.spyOn(API.experimental, "getChatProjectSummaries")
				.mockResolvedValue([]);
			const publishChatWatchEvent = mockChatWatchSocket();
			renderLayout();
			await waitFor(() => expect(getSummaries).toHaveBeenCalledTimes(1));
			await waitFor(() =>
				expect(browserStreamsModule.watchChats).toHaveBeenCalled(),
			);

			publishChatWatchEvent({
				kind,
				chat: { ...MockChat, project_id: "project-a" },
			});

			// The refresh is debounced, so it arrives after the event.
			await waitFor(() => expect(getSummaries).toHaveBeenCalledTimes(2), {
				timeout: 3000,
			});
		},
	);

	it("refreshes project summaries while watch events keep arriving", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		onTestFinished(() => {
			vi.useRealTimers();
		});
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
		const getSummaries = vi
			.spyOn(API.experimental, "getChatProjectSummaries")
			.mockResolvedValue([]);
		const publishChatWatchEvent = mockChatWatchSocket();
		renderLayout();
		await waitFor(() => expect(getSummaries).toHaveBeenCalledTimes(1));
		await waitFor(() =>
			expect(browserStreamsModule.watchChats).toHaveBeenCalled(),
		);

		for (let i = 0; i < 6; i++) {
			publishChatWatchEvent({
				kind: "status_change",
				chat: { ...MockChat, project_id: "project-a" },
			});
			await act(() => vi.advanceTimersByTimeAsync(500));
		}

		expect(getSummaries.mock.calls.length).toBeGreaterThan(1);
	});

	it("does not refresh project summaries on a chat_summary_change event", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		onTestFinished(() => {
			vi.useRealTimers();
		});
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
		const getSummaries = vi
			.spyOn(API.experimental, "getChatProjectSummaries")
			.mockResolvedValue([]);
		const publishChatWatchEvent = mockChatWatchSocket();
		renderLayout();
		await waitFor(() => expect(getSummaries).toHaveBeenCalledTimes(1));
		await waitFor(() =>
			expect(browserStreamsModule.watchChats).toHaveBeenCalled(),
		);

		publishChatWatchEvent({
			kind: "chat_summary_change",
			chat: { ...MockChat, project_id: "project-a" },
		});

		// Past the refresh debounce.
		await act(() => vi.advanceTimersByTimeAsync(2000));
		expect(getSummaries).toHaveBeenCalledTimes(1);
	});
});

describe("AgentsPageLayout organization switching", () => {
	it("refetches organization-scoped MCP servers when switching organizations", async () => {
		vi.spyOn(API, "getAuthenticatedUser").mockResolvedValue({
			...MockUserOwner,
			organization_ids: [MockDefaultOrganization.id, MockOrganization2.id],
		});
		vi.spyOn(API, "getOrganizations").mockResolvedValue([
			MockDefaultOrganization,
			MockOrganization2,
		]);
		vi.spyOn(API, "getEntitlements").mockResolvedValue({
			...MockEntitlements,
			features: {
				...MockEntitlements.features,
				multiple_organizations: {
					enabled: true,
					entitlement: "entitled",
				},
			},
		});
		vi.spyOn(API, "checkAuthorization").mockImplementation(async ({ checks }) =>
			Object.fromEntries(Object.keys(checks).map((key) => [key, true])),
		);
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		vi.spyOn(API, "getAIProviders").mockResolvedValue([]);
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
		vi.spyOn(API.experimental, "getChatProjects").mockResolvedValue([]);
		vi.spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue([]);
		vi.spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => ({
				models: [
					{
						...MockChatModel,
						id: `model-${organizationId}`,
						organization_id: organizationId,
						is_default: true,
					},
				],
				providers: [MockChatModelProviderDescriptor],
				unsupported_providers: [],
			}),
		);
		const getMCPServerConfigs = vi
			.spyOn(API.experimental, "getMCPServerConfigs")
			.mockResolvedValue([]);

		const user = userEvent.setup();
		// The unit environment owns WebSocket, so omit the story's socket decorator.
		const { OrganizationScopedMCPServers } = composeStories({
			...stories,
			default: {
				...stories.default,
				decorators: [withAuthProvider, withDashboardProvider],
			},
		});
		renderWithAuth(<OrganizationScopedMCPServers />, {
			path: "/agents",
			route: "/agents",
			children: [{ index: true, element: <AgentCreatePage /> }],
		});

		await waitFor(() => {
			expect(getMCPServerConfigs).toHaveBeenCalledWith(
				MockDefaultOrganization.id,
			);
		});

		getMCPServerConfigs.mockClear();

		await user.click(
			await screen.findByRole("button", {
				name: `Organization: ${MockDefaultOrganization.display_name}`,
			}),
		);
		await user.click(
			await screen.findByRole("option", {
				name: MockOrganization2.display_name,
			}),
		);

		await waitFor(() => {
			expect(getMCPServerConfigs).toHaveBeenCalledWith(MockOrganization2.id);
		});
	});
});
