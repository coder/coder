import { composeStories } from "@storybook/react-vite";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { useState } from "react";
import {
	focusManager,
	type QueryClient,
	QueryClientProvider,
} from "react-query";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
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
import {
	chatEntityKey,
	projectChatsKey,
	updateInfiniteChatsCache,
} from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import type { Chat } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import { ThemeOverride } from "#/contexts/ThemeProvider";
import { COPY_FAILED_MESSAGE } from "#/hooks/useClipboard";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import { MockChat, MockChatDiffStatus } from "#/testHelpers/chatEntities";
import { MockChatModel } from "#/testHelpers/chatModels";
import { createDeferred } from "#/testHelpers/deferred";
import { mockDragLayout, stubDragDom } from "#/testHelpers/dragDrop";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockChatProject,
	MockChatProjectSummary,
	MockDefaultOrganization,
	MockEntitlements,
	MockOrganization2,
	MockUserOwner,
	MockWorkspace,
	mockApiError,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import themes, { DEFAULT_THEME } from "#/theme";
import {
	AGENT_CHAT_STATUS_ORDER,
	type AgentSidebarFilters,
} from "../../utils/agentSidebarFilters";
import { NIL_UUID } from "../../utils/modelOptions";
import { draftStorageKeys } from "../AgentCreateForm";
import { ChatsSidebar } from "./ChatsSidebar";
import * as stories from "./ChatsSidebar.stories";

// ---- IntersectionObserver mock ----

type IOCallback = (entries: Array<{ isIntersecting: boolean }>) => void;
let observerCallback: IOCallback | null = null;
let observeCount = 0;

class MockIntersectionObserver {
	observe = vi.fn(() => {
		observeCount++;
	});
	disconnect = vi.fn();
	unobserve = vi.fn();

	constructor(cb: IOCallback) {
		observerCallback = cb;
	}
}

// ---- Auth mock ----

vi.mock("#/hooks/useAuthenticated", async () => {
	return {
		useAuthenticated: () => ({
			user: MockUserOwner,
			permissions: {},
			signOut: vi.fn(),
		}),
	};
});

// ---- Helpers ----

const oneWeekAgo = new Date(Date.now() - 7 * 24 * 60 * 60 * 1000).toISOString();

const buildChat = (overrides: Partial<Chat> = {}): Chat => ({
	...MockChat,
	id: "chat-default",
	last_model_config_id: "model-1",
	created_at: oneWeekAgo,
	updated_at: oneWeekAgo,
	...overrides,
});

type WrapperProps = React.PropsWithChildren<{
	organizations?: TypesGen.Organization[];
	initialEntry?: string;
	queryClient?: QueryClient;
	experiments?: TypesGen.Experiment[];
}>;

const Wrapper: React.FC<WrapperProps> = ({
	children,
	organizations = [MockDefaultOrganization],
	initialEntry = "/agents",
	queryClient = createTestQueryClient(),
	experiments = [],
}) => {
	const dashboardValue = {
		entitlements: MockEntitlements,
		experiments,
		appearance: MockAppearanceConfig,
		buildInfo: MockBuildInfo,
		organizations,
		showOrganizations: false,
		canViewOrganizationSettings: false,
	};
	return (
		<QueryClientProvider client={queryClient}>
			<ThemeOverride theme={themes[DEFAULT_THEME]}>
				<TooltipProvider>
					<MemoryRouter initialEntries={[initialEntry]}>
						<DashboardContext.Provider value={dashboardValue}>
							{children}
						</DashboardContext.Provider>
					</MemoryRouter>
				</TooltipProvider>
			</ThemeOverride>
		</QueryClientProvider>
	);
};

const ProjectLocationProbe: React.FC = () => {
	const location = useLocation();
	return <div data-testid="location-pathname">{location.pathname}</div>;
};

const defaultSidebarFilters: AgentSidebarFilters = {
	archiveStatus: "active",
	groupBy: "date",
	prStatuses: [],
	chatStatuses: AGENT_CHAT_STATUS_ORDER,
	unread: false,
	sources: ["created_by_me"],
};

const {
	ArchiveActionsFollowChatStatus,
	ChatWithTurnSummary,
	MobileHeaderActions,
	RenameChatGenerateFillsInput,
} = composeStories(stories);

const defaultProps: React.ComponentProps<typeof ChatsSidebar> = {
	chats: [buildChat({ id: "chat-1", title: "Chat One" })],
	chatErrorReasons: {},
	modelConfigs: [],
	navigateAfterArchive: vi.fn(),
	onRenameTitle: vi.fn(async () => {}),
	onBeforeNewAgent: vi.fn(),
	isSearchDialogOpen: false,
	onSearchDialogOpenChange: vi.fn(),
	isCreating: false,
	sidebarFilters: defaultSidebarFilters,
	onSidebarFiltersChange: vi.fn(),
	currentUserId: MockUserOwner.id,
};

// The sidebar lists pinned projects from their summaries. Unless a test
// mocks the summaries, every project in the projects list is pinned.
beforeEach(() => {
	server.use(
		http.get(
			"/api/experimental/chats/projects/summaries",
			async ({ request }) => {
				const response = await fetch(
					new URL("/api/experimental/chats/projects", request.url),
				);
				if (!response.ok) {
					return response;
				}
				const projects: TypesGen.ChatProject[] = await response.json();
				return HttpResponse.json(
					projects.map((project, index) => ({
						...MockChatProjectSummary,
						project_id: project.id,
						pin_order: index + 1,
					})),
				);
			},
		),
	);
});

describe("ChatsSidebar projects", () => {
	beforeEach(() => {
		server.use(http.get("/api/v2/chats", () => HttpResponse.json([])));
	});

	it("requests an open folder's chats with the sidebar's filters", async () => {
		const requests: URLSearchParams[] = [];
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
			http.get("/api/v2/chats", ({ request }) => {
				requests.push(new URL(request.url).searchParams);
				return HttpResponse.json([]);
			}),
		);

		render(
			<Wrapper initialEntry={`/agents/projects/${MockChatProject.id}`}>
				<ChatsSidebar {...defaultProps} chats={[]} />
			</Wrapper>,
		);

		await waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0].get("project_id")).toBe(MockChatProject.id);
		expect(requests[0].get("q")).toBe("archived:false source:created_by_me");
		expect(requests[0].has("exclude_own_project_chats")).toBe(false);
	});

	it("keeps an open folder's chats in order while the pointer is over the list", async () => {
		const user = userEvent.setup();
		const now = Date.now();
		const mockRecentChat = buildChat({
			id: "recent-chat",
			title: "Recent chat",
			project_id: MockChatProject.id,
			updated_at: new Date(now - 1000).toISOString(),
		});
		const mockOlderChat = buildChat({
			id: "older-chat",
			title: "Older chat",
			project_id: MockChatProject.id,
			updated_at: new Date(now - 2000).toISOString(),
		});
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
			http.get("/api/v2/chats", () =>
				HttpResponse.json([mockRecentChat, mockOlderChat]),
			),
		);
		const queryClient = createTestQueryClient();
		render(
			<Wrapper
				initialEntry={`/agents/projects/${MockChatProject.id}`}
				queryClient={queryClient}
			>
				<ChatsSidebar {...defaultProps} chats={[]} />
			</Wrapper>,
		);
		const recentNode = await screen.findByTestId(
			"agents-tree-node-recent-chat",
		);
		const olderNode = screen.getByTestId("agents-tree-node-older-chat");
		const isOlderChatFirst = () =>
			Boolean(
				olderNode.compareDocumentPosition(recentNode) &
					Node.DOCUMENT_POSITION_FOLLOWING,
			);

		await user.hover(recentNode);
		// A watch event writes newer activity into the folder's cached row.
		act(() =>
			updateInfiniteChatsCache(queryClient, (chats) =>
				chats.map((chat) =>
					chat.id === mockOlderChat.id
						? {
								...chat,
								title: "Older chat with new activity",
								updated_at: new Date(now).toISOString(),
							}
						: chat,
				),
			),
		);
		await screen.findByText("Older chat with new activity");

		expect(isOlderChatFirst()).toBe(false);

		await user.unhover(recentNode);

		expect(isOlderChatFirst()).toBe(true);
	});

	it("opens the folder of an active chat that the sidebar's list leaves out", async () => {
		const requests: URLSearchParams[] = [];
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
			http.get("/api/v2/chats", ({ request }) => {
				requests.push(new URL(request.url).searchParams);
				return HttpResponse.json([]);
			}),
		);
		const mockActiveProjectChat = buildChat({
			id: "project-chat",
			project_id: MockChatProject.id,
		});
		// The chat page loads the active chat into the cache.
		const queryClient = createTestQueryClient();
		queryClient.setQueryDefaults(chatEntityKey(mockActiveProjectChat.id), {
			gcTime: Number.POSITIVE_INFINITY,
		});
		queryClient.setQueryData(
			chatEntityKey(mockActiveProjectChat.id),
			mockActiveProjectChat,
		);

		render(
			<Wrapper
				initialEntry={`/agents/${mockActiveProjectChat.id}`}
				queryClient={queryClient}
			>
				<Routes>
					<Route
						path="/agents/:agentId"
						element={<ChatsSidebar {...defaultProps} chats={[]} />}
					/>
				</Routes>
			</Wrapper>,
		);

		await waitFor(() =>
			expect(requests.map((params) => params.get("project_id"))).toEqual([
				MockChatProject.id,
			]),
		);
	});

	it.each(["hover", "focus"])(
		"loads a closed folder's chats on %s, so opening it sends no request",
		async (trigger) => {
			const user = userEvent.setup();
			const requests: URLSearchParams[] = [];
			server.use(
				http.get("/api/experimental/chats/projects", () =>
					HttpResponse.json([MockChatProject]),
				),
				http.get("/api/v2/chats", ({ request }) => {
					requests.push(new URL(request.url).searchParams);
					return HttpResponse.json([
						buildChat({
							id: "folder-chat",
							title: "Folder chat",
							project_id: MockChatProject.id,
						}),
					]);
				}),
			);

			// Test clients drop unobserved data at once, unlike the app's.
			const queryClient = createTestQueryClient();
			queryClient.setQueryDefaults(projectChatsKey(MockChatProject.id), {
				gcTime: Number.POSITIVE_INFINITY,
			});

			render(
				<Wrapper queryClient={queryClient}>
					<ChatsSidebar {...defaultProps} />
				</Wrapper>,
			);
			const toggle = await screen.findByRole("button", {
				name: `Expand ${MockChatProject.name}`,
			});
			if (trigger === "hover") {
				await user.hover(toggle);
			} else {
				act(() => toggle.focus());
			}
			await waitFor(() => expect(requests).toHaveLength(1));
			expect(requests[0].get("project_id")).toBe(MockChatProject.id);

			await user.click(toggle);
			await screen.findByRole("link", { name: /Folder chat/ });
			expect(requests).toHaveLength(1);
		},
	);

	it("does not load a closed folder's chats when the pointer only passes over it", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		const requests: URLSearchParams[] = [];
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
			http.get("/api/v2/chats", ({ request }) => {
				requests.push(new URL(request.url).searchParams);
				return HttpResponse.json([]);
			}),
		);

		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);
		const toggle = await screen.findByRole("button", {
			name: `Expand ${MockChatProject.name}`,
		});
		await user.hover(toggle);
		await user.unhover(toggle);
		await act(() => vi.advanceTimersByTimeAsync(1000));

		expect(requests).toHaveLength(0);
	});

	it("keeps a newer delete dialog open when an earlier delete finishes", async () => {
		const user = userEvent.setup();
		const mockOtherProject = {
			...MockChatProject,
			id: "other-project",
			name: "Other",
		};
		let finishDelete: () => void = () => {};
		const deleteFinished = new Promise<void>((resolve) => {
			finishDelete = resolve;
		});
		const deletedProjectIds: string[] = [];
		let projectListRequests = 0;
		server.use(
			http.get("/api/experimental/chats/projects", () => {
				projectListRequests += 1;
				return HttpResponse.json([MockChatProject, mockOtherProject]);
			}),
			http.delete(
				"/api/experimental/organizations/:organization/chats/projects/:project",
				async ({ params }) => {
					deletedProjectIds.push(String(params.project));
					if (params.project === MockChatProject.id) {
						await deleteFinished;
					}
					return new HttpResponse(null, { status: 204 });
				},
			),
		);
		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);

		const deleteProject = async (name: string) => {
			await user.click(
				await screen.findByRole("button", {
					name: `Open project actions for ${name}`,
				}),
			);
			await user.click(screen.getByRole("menuitem", { name: "Delete" }));
			await user.type(await screen.findByRole("textbox"), name);
		};

		await deleteProject(MockChatProject.name);
		await user.click(screen.getByRole("button", { name: "Delete" }));
		await waitFor(() =>
			expect(deletedProjectIds).toEqual([MockChatProject.id]),
		);
		await user.keyboard("{Escape}");
		await deleteProject(mockOtherProject.name);
		// One delete runs at a time, so the earlier one keeps its callbacks.
		expect(screen.getByRole("button", { name: /Delete$/ })).toBeDisabled();

		const requestsBeforeFinish = projectListRequests;
		finishDelete();
		// The finished delete refetches the project list.
		await waitFor(() =>
			expect(projectListRequests).toBeGreaterThan(requestsBeforeFinish),
		);
		await user.click(screen.getByRole("button", { name: "Delete" }));
		await waitFor(() =>
			expect(deletedProjectIds).toEqual([
				MockChatProject.id,
				mockOtherProject.id,
			]),
		);
	});

	it("shows the Chats empty state once every chat is known to be in a project", async () => {
		let resolveProjects: () => void = () => {};
		const projectsLoaded = new Promise<void>((resolve) => {
			resolveProjects = resolve;
		});
		let projectsRequested = false;
		server.use(
			http.get("/api/experimental/chats/projects", async () => {
				projectsRequested = true;
				await projectsLoaded;
				return HttpResponse.json([MockChatProject]);
			}),
		);
		const mockProjectChat = buildChat({
			id: "project-chat",
			title: "Project chat",
			organization_id: MockChatProject.organization_id,
			project_id: MockChatProject.id,
		});

		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} chats={[mockProjectChat]} />
			</Wrapper>,
		);

		// The chat's project is still loading, so its chat may yet be unfiled.
		await waitFor(() => expect(projectsRequested).toBe(true));
		expect(screen.queryByText("No chats yet")).toBeNull();

		resolveProjects();
		await screen.findByRole("link", { name: MockChatProject.name });
		expect(screen.getByText("No chats yet")).toBeInTheDocument();
		expect(screen.queryByRole("link", { name: /Project chat/ })).toBeNull();
	});

	it("keeps project chats out of the chat sections while projects load", async () => {
		let resolveProjects: () => void = () => {};
		const projectsLoaded = new Promise<void>((resolve) => {
			resolveProjects = resolve;
		});
		let projectsRequested = false;
		server.use(
			http.get("/api/experimental/chats/projects", async () => {
				projectsRequested = true;
				await projectsLoaded;
				return HttpResponse.json([MockChatProject]);
			}),
		);
		const mockProjectChat = buildChat({
			id: "project-chat",
			title: "Project chat",
			organization_id: MockChatProject.organization_id,
			project_id: MockChatProject.id,
		});
		const mockLooseChat = buildChat({ id: "loose-chat", title: "Loose chat" });

		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[mockProjectChat, mockLooseChat]}
				/>
			</Wrapper>,
		);

		await waitFor(() => expect(projectsRequested).toBe(true));
		await screen.findByRole("link", { name: /Loose chat/ });
		expect(screen.queryByRole("link", { name: /Project chat/ })).toBeNull();

		resolveProjects();
		await screen.findByRole("link", { name: MockChatProject.name });
		expect(screen.queryByRole("link", { name: /Project chat/ })).toBeNull();
	});

	it("counts a collapsed folder's unread chats and hides the count while open", async () => {
		const user = userEvent.setup();
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
			http.get("/api/experimental/chats/projects/summaries", () =>
				HttpResponse.json([{ ...MockChatProjectSummary, own_unread_count: 3 }]),
			),
		);
		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);

		const projectLink = await screen.findByRole("link", {
			name: `${MockChatProject.name}, 3 unread chats`,
		});

		await user.click(
			screen.getByRole("button", { name: `Expand ${MockChatProject.name}` }),
		);
		expect(projectLink).toHaveAccessibleName(MockChatProject.name);
	});

	it("retries a failed projects request", async () => {
		const user = userEvent.setup();
		let requestCount = 0;
		server.use(
			http.get("/api/experimental/chats/projects/summaries", () => {
				requestCount++;
				return requestCount === 1
					? HttpResponse.json(
							{ message: "Projects unavailable" },
							{ status: 500 },
						)
					: HttpResponse.json([]);
			}),
		);

		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);

		await user.click(await screen.findByRole("button", { name: "Retry" }));

		await waitFor(() => expect(requestCount).toBe(2));
	});

	it("refetches the project list when the window regains focus", async () => {
		const getProjects = vi
			.spyOn(API.experimental, "getChatProjects")
			.mockResolvedValue([]);
		onTestFinished(() => {
			focusManager.setFocused(undefined);
			vi.restoreAllMocks();
		});
		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);
		await waitFor(() => expect(getProjects).toHaveBeenCalledTimes(1));

		act(() => {
			focusManager.setFocused(false);
			focusManager.setFocused(true);
		});

		await waitFor(() => expect(getProjects).toHaveBeenCalledTimes(2));
	});

	it("moves focus to the folder toggle when a folder retry succeeds", async () => {
		// Fake timers skip the folder query's retry backoff.
		vi.useFakeTimers({ shouldAdvanceTime: true });
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		let isFolderLoadFailing = true;
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
			http.get("/api/v2/chats", () =>
				isFolderLoadFailing
					? HttpResponse.json({ message: "Chats unavailable" }, { status: 500 })
					: HttpResponse.json([
							buildChat({
								id: "retried-project-chat",
								title: "Retried project chat",
								project_id: MockChatProject.id,
							}),
						]),
			),
		);

		render(
			<Wrapper initialEntry={`/agents/projects/${MockChatProject.id}`}>
				<ChatsSidebar {...defaultProps} chats={[]} />
			</Wrapper>,
		);
		await act(() => vi.advanceTimersByTimeAsync(10_000));
		const retryButton = await screen.findByRole("button", {
			name: `Retry loading chats in ${MockChatProject.name}`,
		});
		isFolderLoadFailing = false;
		retryButton.focus();
		await user.keyboard("{Enter}");

		await waitFor(() =>
			expect(
				screen.getByRole("button", {
					name: `Collapse ${MockChatProject.name}`,
				}),
			).toHaveFocus(),
		);
	});

	it("moves focus to the Projects link when a load empties the focused Pinned section", async () => {
		let finishLoad = () => {};
		const loaded = new Promise<void>((resolve) => {
			finishLoad = resolve;
		});
		server.use(
			http.get("/api/experimental/chats/projects", async () => {
				await loaded;
				return HttpResponse.json([]);
			}),
		);
		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} chats={[]} />
			</Wrapper>,
		);
		const pinnedToggle = await screen.findByRole("button", {
			name: "Collapse Pinned section",
		});
		act(() => pinnedToggle.focus());

		finishLoad();

		await waitFor(() =>
			expect(screen.getByRole("link", { name: "Projects" })).toHaveFocus(),
		);
	});

	it("moves focus to the Pinned toggle when the last folder below pinned chats is unpinned", async () => {
		const user = userEvent.setup();
		const unpin = vi
			.spyOn(API.experimental, "unpinChatProject")
			.mockResolvedValue();
		onTestFinished(() => unpin.mockRestore());
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
		);
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({ id: "pinned", title: "Pinned chat", pin_order: 1 }),
					]}
				/>
			</Wrapper>,
		);

		await user.click(
			await screen.findByRole("button", {
				name: `Open project actions for ${MockChatProject.name}`,
			}),
		);
		await user.click(screen.getByRole("menuitem", { name: "Unpin" }));

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Collapse Pinned section" }),
			).toHaveFocus(),
		);
	});

	it("deletes the viewed project and its drafts, then leaves its page", async () => {
		const user = userEvent.setup();
		const draftKeys = draftStorageKeys(MockChatProject.id);
		localStorage.setItem(draftKeys.text, "project draft");
		localStorage.setItem(draftKeys.attachments, "[]");
		let deletedProjectID: string | undefined;
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
			http.delete(
				"/api/experimental/organizations/:organizationId/chats/projects/:projectId",
				({ params }) => {
					deletedProjectID = String(params.projectId);
					return new HttpResponse(null, { status: 204 });
				},
			),
		);

		render(
			<Wrapper initialEntry={`/agents/projects/${MockChatProject.id}`}>
				<ChatsSidebar {...defaultProps} />
				<ProjectLocationProbe />
			</Wrapper>,
		);

		await user.click(
			await screen.findByRole("button", {
				name: `Open project actions for ${MockChatProject.name}`,
			}),
		);
		await user.click(screen.getByRole("menuitem", { name: "Delete" }));
		await user.type(
			screen.getByLabelText("Name of the project to delete"),
			MockChatProject.name,
		);
		await user.click(screen.getByRole("button", { name: "Delete" }));

		await waitFor(() => {
			expect(deletedProjectID).toBe(MockChatProject.id);
		});
		await waitFor(() => {
			expect(localStorage.getItem(draftKeys.text)).toBeNull();
		});
		expect(localStorage.getItem(draftKeys.attachments)).toBeNull();
		await waitFor(() =>
			expect(screen.getByTestId("location-pathname")).toHaveTextContent(
				/^\/agents$/,
			),
		);
	});

	it("reports a failed project deletion", async () => {
		const user = userEvent.setup();
		const toastError = vi.spyOn(toast, "error");
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
			http.delete(
				"/api/experimental/organizations/:organizationId/chats/projects/:projectId",
				() =>
					HttpResponse.json({ message: "Project is locked" }, { status: 500 }),
			),
		);

		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);

		await user.click(
			await screen.findByRole("button", {
				name: `Open project actions for ${MockChatProject.name}`,
			}),
		);
		await user.click(screen.getByRole("menuitem", { name: "Delete" }));
		await user.type(
			screen.getByLabelText("Name of the project to delete"),
			MockChatProject.name,
		);
		await user.click(screen.getByRole("button", { name: "Delete" }));

		await waitFor(() => {
			expect(toastError).toHaveBeenCalledWith("Project is locked");
		});
	});

	it("names the organization when deleting a project whose name is shared", async () => {
		const user = userEvent.setup();
		const mockOtherProject = {
			...MockChatProject,
			id: "other-project",
			organization_id: MockOrganization2.id,
		};
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject, mockOtherProject]),
			),
		);

		render(
			<Wrapper organizations={[MockDefaultOrganization, MockOrganization2]}>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);

		await user.click(
			await screen.findByRole("button", {
				name: `Open project actions for ${MockChatProject.name} (${MockOrganization2.display_name})`,
			}),
		);
		await user.click(screen.getByRole("menuitem", { name: "Delete" }));

		expect(
			await screen.findByRole("dialog", {
				name: `Delete "${MockChatProject.name}" from ${MockOrganization2.display_name}`,
			}),
		).toBeInTheDocument();
	});

	it("names a pinned chat's project, with its organization when its name is shared", async () => {
		const mockOtherProject = {
			...MockChatProject,
			id: "other-project",
			organization_id: MockOrganization2.id,
		};
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject, mockOtherProject]),
			),
		);
		const label = `${MockChatProject.name} (${MockOrganization2.display_name})`;

		render(
			<Wrapper organizations={[MockDefaultOrganization, MockOrganization2]}>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "pinned-chat",
							title: "Pinned chat",
							project_id: mockOtherProject.id,
							pin_order: 1,
						}),
					]}
				/>
			</Wrapper>,
		);

		const pinnedLink = await screen.findByRole("link", { name: /Pinned chat/ });
		await waitFor(() =>
			expect(pinnedLink).toHaveAccessibleDescription(
				expect.stringContaining(`In project ${label}`),
			),
		);
	});

	it("opens the folder of the project being viewed until the user collapses it", async () => {
		const user = userEvent.setup();
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject]),
			),
		);

		render(
			<Wrapper initialEntry={`/agents/projects/${MockChatProject.id}`}>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);

		await user.click(
			await screen.findByRole("button", {
				name: `Collapse ${MockChatProject.name}`,
			}),
		);
		await user.click(
			screen.getByRole("button", { name: `Expand ${MockChatProject.name}` }),
		);
		expect(
			screen.getByRole("link", { name: MockChatProject.name }),
		).toHaveAttribute("aria-current", "page");
		expect(screen.getByRole("link", { name: "New chat" })).not.toHaveAttribute(
			"aria-current",
		);
	});

	it("keeps other folders open when opening a chat in another project", async () => {
		const user = userEvent.setup();
		const mockOtherProject = {
			...MockChatProject,
			id: "chat-project-2",
			name: "Research",
		};
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject, mockOtherProject]),
			),
		);
		const mockFirstProjectChat = buildChat({
			id: "first-project-chat",
			title: "First project chat",
			organization_id: MockChatProject.organization_id,
			project_id: MockChatProject.id,
		});
		const mockOtherProjectChat = buildChat({
			id: "other-project-chat",
			title: "Other project chat",
			organization_id: mockOtherProject.organization_id,
			project_id: mockOtherProject.id,
		});

		render(
			<Wrapper initialEntry={`/agents/${mockFirstProjectChat.id}`}>
				<Routes>
					<Route
						path="/agents/:agentId"
						element={
							<ChatsSidebar
								{...defaultProps}
								chats={[mockFirstProjectChat, mockOtherProjectChat]}
							/>
						}
					/>
				</Routes>
			</Wrapper>,
		);

		await user.click(
			await screen.findByRole("button", {
				name: `Expand ${mockOtherProject.name}`,
			}),
		);
		await user.click(screen.getByRole("link", { name: /Other project chat/ }));

		await waitFor(() =>
			expect(
				screen.getByRole("link", { name: /Other project chat/ }),
			).toHaveAttribute("aria-current", "page"),
		);
		expect(
			screen.getByRole("button", { name: `Collapse ${MockChatProject.name}` }),
		).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: `Collapse ${mockOtherProject.name}` }),
		).toBeInTheDocument();
	});
});

describe("ChatsSidebar unpin focus", () => {
	const mockOpsProject = { ...MockChatProject, id: "ops", name: "Ops" };
	const renderPinnedProjects = (projects: TypesGen.ChatProject[]) => {
		let pinnedProjects = projects;
		server.use(
			http.get("/api/v2/chats", () => HttpResponse.json([])),
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json(projects),
			),
			http.get("/api/experimental/chats/projects/summaries", () =>
				HttpResponse.json(
					pinnedProjects.map((project, index) => ({
						...MockChatProjectSummary,
						project_id: project.id,
						pin_order: index + 1,
					})),
				),
			),
			http.delete(
				"/api/experimental/organizations/:organization/chats/projects/:project/pin",
				({ params }) => {
					pinnedProjects = pinnedProjects.filter(
						(project) => project.id !== params.project,
					);
					return new HttpResponse(null, { status: 204 });
				},
			),
		);
		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} />
			</Wrapper>,
		);
	};
	const unpinWithKeyboard = async (projectName: string) => {
		const user = userEvent.setup();
		const link = await screen.findByRole("link", { name: projectName });
		act(() => {
			link.focus();
		});
		await user.tab();
		await user.keyboard("{Enter}");
		await user.click(await screen.findByRole("menuitem", { name: "Unpin" }));
	};

	it("removes the folder before the unpin request settles", async () => {
		renderPinnedProjects([MockChatProject]);
		server.use(
			http.delete(
				"/api/experimental/organizations/:organization/chats/projects/:project/pin",
				() => new Promise<never>(() => {}),
			),
		);
		await unpinWithKeyboard(MockChatProject.name);

		await waitFor(() =>
			expect(
				screen.queryByRole("link", { name: MockChatProject.name }),
			).toBeNull(),
		);
	});

	it.each([
		{ unpinned: MockChatProject.name, next: mockOpsProject.name },
		{ unpinned: mockOpsProject.name, next: MockChatProject.name },
	])(
		"moves focus from unpinned $unpinned to the folder of $next",
		async ({ unpinned, next }) => {
			renderPinnedProjects([MockChatProject, mockOpsProject]);
			await unpinWithKeyboard(unpinned);

			await waitFor(() =>
				expect(
					screen.getByRole("button", { name: `Expand ${next}` }),
				).toHaveFocus(),
			);
		},
	);

	it("moves focus to the Projects nav item after unpinning the last project", async () => {
		renderPinnedProjects([MockChatProject]);
		await unpinWithKeyboard(MockChatProject.name);

		await waitFor(() =>
			expect(screen.getByRole("link", { name: "Projects" })).toHaveFocus(),
		);
	});

	it("moves focus to the chat filters after unpinning the last project on a small screen", async () => {
		Element.prototype.checkVisibility = function () {
			return !this.closest("nav");
		};
		onTestFinished(() => {
			Reflect.deleteProperty(Element.prototype, "checkVisibility");
		});
		renderPinnedProjects([MockChatProject]);
		await unpinWithKeyboard(MockChatProject.name);

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Filter agents" }),
			).toHaveFocus(),
		);
	});
});

describe("ChatsSidebar Projects link", () => {
	it("opens the projects page", async () => {
		const user = userEvent.setup();
		render(
			<Wrapper initialEntry={`/agents/projects/${MockChatProject.id}`}>
				<ChatsSidebar {...defaultProps} />
				<ProjectLocationProbe />
			</Wrapper>,
		);

		await user.click(screen.getByRole("link", { name: "Projects" }));
		await waitFor(() =>
			expect(screen.getByTestId("location-pathname").textContent).toBe(
				"/agents/projects",
			),
		);
	});
});

it("opens the Automations page", async () => {
	const user = userEvent.setup();
	render(
		<Wrapper initialEntry="/agents/chat-1" experiments={["chat-automations"]}>
			<ChatsSidebar {...defaultProps} />
			<ProjectLocationProbe />
		</Wrapper>,
	);
	await user.click(screen.getByRole("link", { name: "Automations" }));
	await waitFor(() => {
		expect(screen.getByTestId("location-pathname").textContent).toBe(
			"/agents/automations",
		);
	});
});

describe("ChatsSidebar section switcher", () => {
	const LocationProbe: React.FC = () => {
		const location = useLocation();
		return <div data-testid="location-pathname">{location.pathname}</div>;
	};

	it.each([
		["Workspaces", "/workspaces"],
		["Templates", "/templates"],
		["Agents", "/agents"],
	])("navigates to %s", async (label, pathname) => {
		const user = userEvent.setup();

		render(
			<Wrapper initialEntry="/agents/chat-1">
				<ChatsSidebar {...defaultProps} />
				<LocationProbe />
			</Wrapper>,
		);

		await user.click(screen.getByRole("button", { name: "Agents" }));
		await user.click(await screen.findByRole("menuitem", { name: label }));

		await waitFor(() => {
			expect(screen.getByTestId("location-pathname").textContent).toBe(
				pathname,
			);
		});
	});
});

describe("ChatsSidebar search dialog", () => {
	const SidebarWithSearchState: React.FC = () => {
		const [open, setOpen] = useState(false);
		return (
			<ChatsSidebar
				{...defaultProps}
				isSearchDialogOpen={open}
				onSearchDialogOpenChange={setOpen}
			/>
		);
	};

	it("returns focus to the search button when dismissed", async () => {
		const user = userEvent.setup();
		render(
			<Wrapper>
				<SidebarWithSearchState />
			</Wrapper>,
		);

		const [searchButton] = screen.getAllByRole("button", {
			name: "Search chats",
		});
		// isMac() returns false in our Vitest environment, which is set to jsdom
		expect(searchButton).toHaveAttribute("aria-keyshortcuts", "Control+K");
		searchButton.focus();
		await user.keyboard("{Enter}");
		await waitFor(() => {
			expect(
				screen.getByRole("combobox", { name: "Search chats" }),
			).toHaveFocus();
		});

		await user.keyboard("{Escape}");
		await waitFor(() => {
			expect(searchButton).toHaveFocus();
		});
	});

	it("toggles search with Ctrl+K and clears the query on reopen", async () => {
		const user = userEvent.setup();
		render(
			<Wrapper>
				<MobileHeaderActions />
			</Wrapper>,
		);

		const [searchButton] = screen.getAllByRole("button", {
			name: "Search chats",
		});
		await user.click(searchButton);
		const clickedSearchInput = await screen.findByRole("combobox", {
			name: "Search chats",
		});
		await waitFor(() => expect(clickedSearchInput).toHaveFocus());
		await user.keyboard("{Escape}");
		await waitFor(() =>
			expect(
				screen.queryByRole("combobox", { name: "Search chats" }),
			).toBeNull(),
		);

		await user.keyboard("{Control>}k{/Control}");
		const searchInput = await screen.findByRole("combobox", {
			name: "Search chats",
		});
		await waitFor(() => {
			expect(searchInput).toHaveFocus();
		});

		await user.type(searchInput, "Fix");
		expect(searchInput).toHaveValue("Fix");

		await user.keyboard("{Control>}k{/Control}");
		await waitFor(() => {
			expect(
				screen.queryByRole("combobox", { name: "Search chats" }),
			).toBeNull();
		});

		await user.keyboard("{Control>}k{/Control}");
		const reopenedInput = await screen.findByRole("combobox", {
			name: "Search chats",
		});
		expect(reopenedInput).toHaveValue("");
	});
});

describe("ChatsSidebar sections", () => {
	it("renders another user's shared chats in Shared with you regardless of pin order", () => {
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "pinned-shared-chat",
							title: "Pinned shared chat",
							shared: true,
							pin_order: 1,
						}),
						buildChat({
							id: "shared-chat",
							title: "Shared chat",
							owner_id: "sharing-user-id",
							shared: true,
						}),
						buildChat({
							id: "shared-chat-pinned-by-owner",
							title: "Shared chat pinned by its owner",
							owner_id: "sharing-user-id",
							shared: true,
							pin_order: 1,
						}),
						buildChat({
							id: "owned-shared-chat",
							title: "Owned shared chat",
							shared: true,
							updated_at: new Date().toISOString(),
						}),
						buildChat({
							id: "owned-chat",
							title: "Owned chat",
							updated_at: new Date().toISOString(),
						}),
					]}
				/>
			</Wrapper>,
		);

		const pinnedSection = screen.getByTestId("agents-section-toggle-Pinned");
		const pinnedSharedNode = screen.getByTestId(
			"agents-tree-node-pinned-shared-chat",
		);
		const sharedSection = screen.getByTestId(
			"agents-section-toggle-Shared-with-you",
		);
		const sharedNode = screen.getByTestId("agents-tree-node-shared-chat");
		const todaySection = screen.getByTestId("agents-section-toggle-Today");
		const ownedNode = screen.getByTestId("agents-tree-node-owned-chat");

		expect(pinnedSection).toHaveTextContent("Pinned (1)");
		expect(sharedSection).toHaveTextContent("Shared with you (2)");
		expect(todaySection).toHaveTextContent("Today (2)");
		expect(
			pinnedSection.compareDocumentPosition(pinnedSharedNode) &
				Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		expect(
			pinnedSharedNode.compareDocumentPosition(sharedSection) &
				Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		expect(
			sharedSection.compareDocumentPosition(sharedNode) &
				Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		expect(
			sharedNode.compareDocumentPosition(todaySection) &
				Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		expect(
			todaySection.compareDocumentPosition(ownedNode) &
				Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
	});

	it("keeps rows in their section and order while the pointer is over the list", async () => {
		const user = userEvent.setup();
		const queryClient = createTestQueryClient();
		const now = Date.now();
		const mockRecentChat = buildChat({
			id: "recent-chat",
			title: "Recent chat",
			updated_at: new Date(now - 1000).toISOString(),
		});
		const mockOlderChat = buildChat({ id: "older-chat", title: "Older chat" });
		const renderChats = (chats: readonly Chat[]) => (
			<Wrapper queryClient={queryClient}>
				<ChatsSidebar {...defaultProps} chats={chats} />
			</Wrapper>
		);
		const { rerender } = render(renderChats([mockRecentChat, mockOlderChat]));
		const recentNode = screen.getByTestId("agents-tree-node-recent-chat");

		await user.hover(recentNode);
		// A watch event or refetch moves the older chat to the top of Today.
		const mockUpdatedOlderChat = {
			...mockOlderChat,
			updated_at: new Date(now).toISOString(),
		};
		rerender(renderChats([mockUpdatedOlderChat, mockRecentChat]));

		expect(screen.getByTestId("agents-section-toggle-Today")).toHaveTextContent(
			"Today (1)",
		);
		expect(
			screen.getByTestId("agents-section-toggle-Past-7-days"),
		).toHaveTextContent("Past 7 days (1)");

		await user.unhover(recentNode);

		expect(screen.getByTestId("agents-section-toggle-Today")).toHaveTextContent(
			"Today (2)",
		);
		expect(
			screen
				.getByTestId("agents-tree-node-older-chat")
				.compareDocumentPosition(recentNode) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();

		// A chat that appears above the hovered row waits for the pointer to
		// leave, so the row under the pointer stays where it is.
		await user.hover(recentNode);
		const mockNewChat = buildChat({
			id: "new-chat",
			title: "New chat",
			updated_at: new Date(now + 1000).toISOString(),
		});
		rerender(renderChats([mockNewChat, mockUpdatedOlderChat, mockRecentChat]));

		expect(screen.getByTestId("agents-section-toggle-Today")).toHaveTextContent(
			"Today (2)",
		);

		await user.unhover(recentNode);

		expect(screen.getByTestId("agents-section-toggle-Today")).toHaveTextContent(
			"Today (3)",
		);
		expect(
			screen
				.getByTestId("agents-tree-node-new-chat")
				.compareDocumentPosition(
					screen.getByTestId("agents-tree-node-older-chat"),
				) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
	});

	it("lets the list take its new order once the pointer rests", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
		const queryClient = createTestQueryClient();
		const now = Date.now();
		const mockRecentChat = buildChat({
			id: "recent-chat",
			title: "Recent chat",
			updated_at: new Date(now - 1000).toISOString(),
		});
		const mockOlderChat = buildChat({ id: "older-chat", title: "Older chat" });
		const renderChats = (chats: readonly Chat[]) => (
			<Wrapper queryClient={queryClient}>
				<ChatsSidebar {...defaultProps} chats={chats} />
			</Wrapper>
		);
		const { rerender } = render(renderChats([mockRecentChat, mockOlderChat]));

		await user.hover(screen.getByTestId("agents-tree-node-recent-chat"));
		// Fake timers hold back the render that the hover scheduled.
		await act(async () => {});
		rerender(
			renderChats([
				{ ...mockOlderChat, updated_at: new Date(now).toISOString() },
				mockRecentChat,
			]),
		);

		expect(screen.getByTestId("agents-section-toggle-Today")).toHaveTextContent(
			"Today (1)",
		);

		await act(() => vi.advanceTimersByTimeAsync(5000));

		expect(screen.getByTestId("agents-section-toggle-Today")).toHaveTextContent(
			"Today (2)",
		);
	});

	it("shows a next page's rows in their status section while the pointer is over the list", async () => {
		const user = userEvent.setup();
		const queryClient = createTestQueryClient();
		const mockIdleChat = buildChat({
			id: "idle-chat",
			title: "Idle chat",
			status: "waiting",
			updated_at: new Date(Date.now() - 1000).toISOString(),
		});
		const mockPausedChat = buildChat({
			id: "paused-chat",
			title: "Paused chat",
			status: "paused",
		});
		const renderChats = (chats: readonly Chat[]) => (
			<Wrapper queryClient={queryClient}>
				<ChatsSidebar
					{...defaultProps}
					chats={chats}
					sidebarFilters={{ ...defaultSidebarFilters, groupBy: "chat_status" }}
				/>
			</Wrapper>
		);
		const { rerender } = render(renderChats([mockIdleChat, mockPausedChat]));

		await user.hover(screen.getByTestId("agents-tree-node-idle-chat"));
		// The next page lists an older idle chat, which ends the Idle section
		// above the paused chat.
		const mockOlderIdleChat = buildChat({
			id: "older-idle-chat",
			title: "Older idle chat",
			status: "waiting",
		});
		rerender(renderChats([mockIdleChat, mockPausedChat, mockOlderIdleChat]));

		expect(screen.getByTestId("agents-section-toggle-Idle")).toHaveTextContent(
			"Idle (2)",
		);
	});

	it("shows the active chat while the pointer is over the list", async () => {
		const user = userEvent.setup();
		const queryClient = createTestQueryClient();
		const mockListedChat = buildChat({ id: "listed-chat", title: "Listed" });
		const mockCreatedChat = buildChat({
			id: "created-chat",
			title: "Created",
			updated_at: new Date(Date.now() + 1000).toISOString(),
		});
		const renderChats = (chats: readonly Chat[]) => (
			// The user just created the chat, so the route already names it.
			<Wrapper queryClient={queryClient} initialEntry="/agents/created-chat">
				<Routes>
					<Route
						path="/agents/:agentId"
						element={<ChatsSidebar {...defaultProps} chats={chats} />}
					/>
				</Routes>
			</Wrapper>
		);
		const { rerender } = render(renderChats([mockListedChat]));

		await user.hover(screen.getByTestId("agents-tree-node-listed-chat"));
		rerender(renderChats([mockCreatedChat, mockListedChat]));

		expect(
			screen
				.getByTestId("agents-tree-node-created-chat")
				.compareDocumentPosition(
					screen.getByTestId("agents-tree-node-listed-chat"),
				) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
	});

	it("shows a new filter's list in its own order while the pointer is over the list", async () => {
		const user = userEvent.setup();
		const queryClient = createTestQueryClient();
		const now = Date.now();
		const mockRecentChat = buildChat({
			id: "recent-chat",
			title: "Recent chat",
			updated_at: new Date(now - 1000).toISOString(),
		});
		const mockOlderChat = buildChat({ id: "older-chat", title: "Older chat" });
		const renderChats = (
			chats: readonly Chat[],
			sidebarFilters: AgentSidebarFilters,
		) => (
			<Wrapper queryClient={queryClient}>
				<ChatsSidebar
					{...defaultProps}
					chats={chats}
					sidebarFilters={sidebarFilters}
				/>
			</Wrapper>
		);
		const { rerender } = render(
			renderChats([mockRecentChat, mockOlderChat], defaultSidebarFilters),
		);
		const recentNode = screen.getByTestId("agents-tree-node-recent-chat");

		await user.hover(recentNode);
		// New filters fetch a new list, here with the older chat updated.
		rerender(
			renderChats(
				[
					{ ...mockOlderChat, updated_at: new Date(now).toISOString() },
					mockRecentChat,
				],
				{ ...defaultSidebarFilters, prStatuses: ["open"] },
			),
		);

		expect(screen.getByTestId("agents-section-toggle-Today")).toHaveTextContent(
			"Today (2)",
		);
		expect(
			screen
				.getByTestId("agents-tree-node-older-chat")
				.compareDocumentPosition(recentNode) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
	});
});

describe("ChatsSidebar pin actions", () => {
	afterEach(() => vi.restoreAllMocks());

	it.each([
		{ action: "Pin agent", pinOrder: 0, expectedOrder: 1 },
		{ action: "Unpin agent", pinOrder: 1, expectedOrder: 0 },
	])(
		"$action updates the chat",
		async ({ action, pinOrder, expectedOrder }) => {
			const user = userEvent.setup();
			const update = vi
				.spyOn(API.experimental, "updateChat")
				.mockResolvedValue(undefined);
			render(
				<Wrapper>
					<ChatsSidebar
						{...defaultProps}
						chats={[
							buildChat({
								id: "pin-chat",
								title: "Pin chat",
								pin_order: pinOrder,
							}),
						]}
					/>
				</Wrapper>,
			);
			await user.click(
				screen.getByRole("button", { name: "Open actions for Pin chat" }),
			);
			await user.click(await screen.findByRole("menuitem", { name: action }));
			await waitFor(() =>
				expect(update).toHaveBeenCalledWith("pin-chat", {
					pin_order: expectedOrder,
				}),
			);
		},
	);
});

const DRAG_INSTRUCTIONS = /pick up a chat/i;

describe("ChatsSidebar move to project", () => {
	const mockBillingProject = {
		...MockChatProject,
		id: "billing-project",
		name: "Billing",
	};

	const renderSidebar = (chats: Chat[]) =>
		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} chats={chats} />
			</Wrapper>,
		);

	let projectRequests = 0;
	beforeEach(() => {
		projectRequests = 0;
		server.use(
			http.get("/api/experimental/chats/projects", () => {
				projectRequests += 1;
				return HttpResponse.json([MockChatProject, mockBillingProject]);
			}),
			http.get("/api/experimental/chats/projects/summaries", () =>
				HttpResponse.json([MockChatProjectSummary]),
			),
		);
	});

	afterEach(() => vi.restoreAllMocks());

	const selectMoveTarget = async (user: MenuUser, target: string) => {
		await user.click(
			await screen.findByRole("button", {
				name: "Open actions for Fix invoice dates",
			}),
		);
		await selectSubmenuItem(user, "Move to project", "menuitem", target);
	};

	it.each([
		{ target: "Billing", projectId: mockBillingProject.id },
		{ target: "Remove from project", projectId: NIL_UUID },
	])("moves a chat with $target", async ({ target, projectId }) => {
		const user = userEvent.setup();
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		renderSidebar([
			buildChat({
				id: "c1",
				title: "Fix invoice dates",
				organization_id: MockChatProject.organization_id,
				project_id: MockChatProject.id,
			}),
		]);

		// Folders start closed, and MockChatProject is the Launch folder.
		await user.click(
			await screen.findByRole("button", { name: "Expand Launch" }),
		);
		await selectMoveTarget(user, target);

		await waitFor(() =>
			expect(update).toHaveBeenCalledWith("c1", { project_id: projectId }),
		);
		expect(projectRequests).toBe(1);
	});

	it("moves a paused chat, whose queued edit blocks only archiving", async () => {
		const user = userEvent.setup();
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		renderSidebar([
			buildChat({
				id: "c1",
				title: "Fix invoice dates",
				organization_id: MockChatProject.organization_id,
				status: "paused",
			}),
		]);

		await selectMoveTarget(user, "Billing");

		await waitFor(() =>
			expect(update).toHaveBeenCalledWith("c1", {
				project_id: mockBillingProject.id,
			}),
		);
	});

	it("shows the server message when the server refuses a move", async () => {
		const user = userEvent.setup();
		const toastError = vi.spyOn(toast, "error");
		let refuseMove: (error: unknown) => void = () => {};
		vi.spyOn(API.experimental, "updateChat").mockReturnValue(
			new Promise((_, reject) => {
				refuseMove = reject;
			}),
		);
		renderSidebar([
			buildChat({
				id: "c1",
				title: "Fix invoice dates",
				organization_id: MockChatProject.organization_id,
			}),
		]);

		await selectMoveTarget(user, "Billing");
		// The menu closed on select, so the toast must outlive it.
		refuseMove(mockApiError({ message: "Cannot move an active chat." }));

		await waitFor(() =>
			expect(toastError).toHaveBeenCalledWith("Cannot move an active chat."),
		);
	});

	it("sends no request for the current project", async () => {
		const user = userEvent.setup();
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		renderSidebar([
			buildChat({
				id: "c1",
				title: "Fix invoice dates",
				organization_id: MockChatProject.organization_id,
				project_id: MockChatProject.id,
			}),
		]);

		await user.click(
			await screen.findByRole("button", { name: "Expand Launch" }),
		);
		await selectMoveTarget(user, "Launch");
		await selectMoveTarget(user, "Billing");

		// A request from Launch would come first and fail the exact call list.
		await waitFor(() => expect(update).toHaveBeenCalled());
		expect(update.mock.calls).toEqual([
			["c1", { project_id: mockBillingProject.id }],
		]);
	});

	it("lets keyboard users reach a blocked move and read why", async () => {
		const user = userEvent.setup();
		renderSidebar([
			buildChat({
				id: "c1",
				title: "Fix invoice dates",
				organization_id: MockChatProject.organization_id,
				status: "running",
			}),
		]);

		await user.click(
			await screen.findByRole("button", {
				name: "Open actions for Fix invoice dates",
			}),
		);
		await focusMenuItem(user, "menuitem", "Move to project");
		const trigger = screen.getByRole("menuitem", { name: "Move to project" });
		expect(trigger).toHaveAccessibleDescription(
			"Interrupt or wait for the agent to finish first.",
		);
		await user.keyboard("{ArrowRight}{Enter}");
		expect(trigger).toHaveAttribute("aria-expanded", "false");
	});
});

const nextFrame = () =>
	act(
		() =>
			new Promise<void>((resolve) => requestAnimationFrame(() => resolve())),
	);

describe("ChatsSidebar project drops", () => {
	beforeEach(stubDragDom);

	const mockBillingProject = {
		...MockChatProject,
		id: "billing",
		name: "Billing",
	};
	const mockOpsProject = {
		...mockBillingProject,
		id: "ops",
		name: "Ops",
		organization_id: "other-org",
	};

	const renderSidebar = (chats: Chat[], projects: TypesGen.ChatProject[]) => {
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json(projects),
			),
		);
		return render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} chats={chats} />
			</Wrapper>,
		);
	};

	const box = (y: number, height: number) =>
		DOMRect.fromRect({ x: 0, y, width: 300, height });

	// dnd-kit clips each target by its ancestors' boxes, so an ancestor of
	// several targets gets a box around all of them.
	const layoutDropTargets = (
		row: string,
		rowTop: number,
		scrollTop = () => 0,
	) => {
		const rowLink = screen.getByRole("link", { name: new RegExp(row) });
		const targets = [
			{
				node: screen.getByRole("link", { name: "Billing" }),
				top: 0,
				height: 80,
			},
			{ node: screen.getByRole("link", { name: "Ops" }), top: 100, height: 40 },
			{
				node: screen.getByRole("heading", { name: "Chats" }),
				top: 200,
				height: 300,
			},
		];
		mockDragLayout((element) => {
			const held = targets.filter(({ node }) => element.contains(node));
			if (held.length > 1) {
				return box(-40 - scrollTop(), 640);
			}
			if (held.length === 1) {
				return box(held[0].top - scrollTop(), held[0].height);
			}
			return element.contains(rowLink)
				? box(rowTop - scrollTop(), 40)
				: box(0, 0);
		});
	};

	// user-event's pointer API leaves dnd-kit's updates outside act, and its
	// drop sends no request, so the gesture uses fireEvent.
	const mouseDragRow = async (
		row: string,
		dropY: number,
		beforeDrop?: () => void,
	) => {
		const pointer = { pointerId: 1, isPrimary: true, pointerType: "mouse" };
		fireEvent.pointerDown(screen.getByRole("link", { name: new RegExp(row) }), {
			...pointer,
			clientX: 10,
			clientY: 250,
		});
		fireEvent.pointerMove(document, { ...pointer, clientX: 10, clientY: 260 });
		await nextFrame();
		fireEvent.pointerMove(document, {
			...pointer,
			clientX: 10,
			clientY: dropY,
		});
		await nextFrame();
		if (beforeDrop) {
			beforeDrop();
			await nextFrame();
		}
		fireEvent.pointerUp(document, { ...pointer, clientX: 10, clientY: dropY });
		// The request goes out after the mutation's async onMutate.
		await act(() => new Promise((resolve) => setTimeout(resolve, 0)));
	};

	const dragRowOntoBilling = async (row: string) => {
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		layoutDropTargets(row, 240);
		await mouseDragRow(row, 40);
		return update.mock.calls;
	};

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it.each<{ outcome: string; row: string; chat: Partial<Chat>; body?: string }>(
		[
			{
				outcome: "moves",
				row: "Free chat",
				chat: {},
				body: mockBillingProject.id,
			},
			{
				outcome: "moves nothing",
				row: "Pinned chat",
				// A pinned row drags only to reorder the pins.
				chat: { pin_order: 1 },
			},
			{
				outcome: "moves nothing",
				row: "Shared chat",
				chat: { owner_id: "sharing-user-id", shared: true },
			},
			{
				outcome: "moves nothing",
				row: "Busy chat",
				chat: { status: "running" },
			},
			{
				outcome: "moves nothing",
				row: "Archived chat",
				chat: { archived: true },
			},
			{
				outcome: "moves nothing",
				row: "Parent chat",
				// A running subagent blocks the move, as it blocks archiving.
				chat: {
					children: [
						buildChat({ id: "c2", parent_chat_id: "c1", status: "running" }),
					],
				},
			},
		],
	)("$outcome on a mouse drag of $row", async ({ row, chat, body }) => {
		renderSidebar(
			[
				buildChat({
					id: "c1",
					title: row,
					organization_id: mockBillingProject.organization_id,
					...chat,
				}),
			],
			[mockBillingProject, mockOpsProject],
		);
		await screen.findByRole("link", { name: "Billing" });

		expect(await dragRowOntoBilling(row)).toEqual(
			body ? [["c1", { project_id: body }]] : [],
		);
	});

	it("moves nothing on a mouse drag of a project chat onto its own folder", async () => {
		server.use(http.get("/api/v2/chats", () => HttpResponse.json([])));
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([mockBillingProject, mockOpsProject]),
			),
		);
		render(
			<Wrapper initialEntry={`/agents/projects/${mockBillingProject.id}`}>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "c1",
							title: "Fix invoice dates",
							organization_id: mockBillingProject.organization_id,
							project_id: mockBillingProject.id,
						}),
					]}
				/>
			</Wrapper>,
		);
		await screen.findByRole("link", { name: /Fix invoice dates/ });
		layoutDropTargets("Fix invoice dates", 240);

		await mouseDragRow("Fix invoice dates", 40);
		expect(update).not.toHaveBeenCalled();
	});

	// A failed projects request shows project chats under Chats, where a drop
	// would remove them from their project.
	it("moves nothing on a mouse drag into Chats of a chat whose project did not load", async () => {
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json({ message: "Projects unavailable" }, { status: 500 }),
			),
		);
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "c1",
							title: "Fix invoice dates",
							project_id: mockBillingProject.id,
						}),
					]}
				/>
			</Wrapper>,
		);
		await screen.findByRole("button", { name: "Retry" });
		const chatLink = screen.getByRole("link", { name: /Fix invoice dates/ });
		const chatsHeading = screen.getByRole("heading", { name: "Chats" });
		// Chats holds the row here and needs its own box, and the folder links
		// that layoutDropTargets needs do not render.
		mockDragLayout((element) => {
			if (element.contains(chatsHeading)) {
				return box(200, 300);
			}
			return element.contains(chatLink) ? box(240, 40) : box(0, 0);
		});

		// The drop lands in the Chats box, and the announcement proves that it
		// ran, so the no-request check cannot pass without reaching the rule.
		await mouseDragRow("Fix invoice dates", 270);
		await waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent(/was dropped/),
		);

		expect(update).not.toHaveBeenCalled();
	});

	// The pointer picks the target, so a drop on a muted folder moves nothing.
	it("moves nothing on a mouse drop on another organization's folder", async () => {
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		renderSidebar(
			[
				buildChat({
					id: "c1",
					title: "Free chat",
					organization_id: mockBillingProject.organization_id,
				}),
			],
			[mockBillingProject, mockOpsProject],
		);
		await screen.findByRole("link", { name: "Billing" });
		// The press lands 30 pixels below the row's top, so with the pointer on
		// Ops the dragged row reaches into Billing.
		layoutDropTargets("Free chat", 220);

		await mouseDragRow("Free chat", 102);
		await waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent(
				"Chat Free chat was dropped. It did not move.",
			),
		);

		expect(update).not.toHaveBeenCalled();
	});

	// A wheel turn scrolls the list under a still pointer, so the drop must
	// follow what is under the pointer after the scroll.
	it("moves nothing when the list scrolls another organization's folder under the pointer", async () => {
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		renderSidebar(
			[
				buildChat({
					id: "c1",
					title: "Free chat",
					organization_id: mockBillingProject.organization_id,
				}),
			],
			[mockBillingProject, mockOpsProject],
		);
		await screen.findByRole("link", { name: "Billing" });
		let scrollTop = 0;
		layoutDropTargets("Free chat", 240, () => scrollTop);

		await mouseDragRow("Free chat", 40, () => {
			scrollTop = 80;
			fireEvent.scroll(document);
		});
		await waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent(
				"Chat Free chat was dropped. It did not move.",
			),
		);

		expect(update).not.toHaveBeenCalled();
	});

	it("keeps a row mounted when its chat starts running", async () => {
		const user = userEvent.setup();
		const chat = buildChat({ id: "c1", title: "Fix invoice dates" });
		const StatusChange: React.FC = () => {
			const [status, setStatus] = useState<TypesGen.ChatStatus>("waiting");
			return (
				<>
					<button type="button" onClick={() => setStatus("running")}>
						Start
					</button>
					<ChatsSidebar {...defaultProps} chats={[{ ...chat, status }]} />
				</>
			);
		};
		server.use(
			http.get("/api/experimental/chats/projects", () => HttpResponse.json([])),
		);
		render(
			<Wrapper>
				<StatusChange />
			</Wrapper>,
		);
		const link = await screen.findByRole("link", { name: /Fix invoice dates/ });

		await user.click(screen.getByRole("button", { name: "Start" }));

		expect(screen.getByRole("link", { name: /Fix invoice dates/ })).toBe(link);
	});

	it.each([
		{
			rowTop: 240,
			key: "[ArrowUp]",
			projectId: undefined,
			body: mockBillingProject.id,
			to: "project Billing",
		},
		{
			rowTop: 40,
			key: "[ArrowUp]",
			projectId: mockBillingProject.id,
			body: NIL_UUID,
			to: "Chats",
		},
	])("drops a chat on $to", async ({ rowTop, key, projectId, body, to }) => {
		const user = userEvent.setup();
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		renderSidebar(
			[
				buildChat({
					id: "c1",
					title: "Fix invoice dates",
					organization_id: mockBillingProject.organization_id,
					project_id: projectId,
				}),
			],
			[mockBillingProject, mockOpsProject],
		);
		await user.click(
			await screen.findByRole("button", { name: "Expand Billing" }),
		);
		layoutDropTargets("Fix invoice dates", rowTop);

		screen
			.getByRole("link", {
				name: /Fix invoice dates/,
				description: DRAG_INSTRUCTIONS,
			})
			.focus();
		await user.keyboard("[Space]");
		await user.keyboard(key);
		await waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent(
				`Chat Fix invoice dates is over ${to}.`,
			),
		);
		await user.keyboard("[Space]");

		await waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent(
				`Chat Fix invoice dates was dropped on ${to}.`,
			),
		);
		await waitFor(() =>
			expect(update).toHaveBeenCalledWith("c1", { project_id: body }),
		);
		expect(update).toHaveBeenCalledTimes(1);
	});

	it("drops a chat on a folder that the key scrolls into view", async () => {
		const user = userEvent.setup();
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockResolvedValue(undefined);
		renderSidebar(
			[
				buildChat({
					id: "c1",
					title: "Fix invoice dates",
					organization_id: mockBillingProject.organization_id,
				}),
			],
			[mockBillingProject, mockOpsProject],
		);
		await user.click(
			await screen.findByRole("button", { name: "Expand Billing" }),
		);
		let scrollTop = 0;
		layoutDropTargets("Fix invoice dates", 400, () => scrollTop);
		vi.spyOn(HTMLElement.prototype, "scrollIntoView").mockImplementation(() => {
			scrollTop = -150;
		});

		screen
			.getByRole("link", {
				name: /Fix invoice dates/,
				description: DRAG_INSTRUCTIONS,
			})
			.focus();
		await user.keyboard("[Space]");
		await user.keyboard("[ArrowUp]");
		await waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent(
				"Chat Fix invoice dates is over project Billing.",
			),
		);
		await user.keyboard("[Space]");

		await waitFor(() =>
			expect(update).toHaveBeenCalledWith("c1", {
				project_id: mockBillingProject.id,
			}),
		);
	});

	describe("with Pinned collapsed", () => {
		const renderCollapsedPinned = async () => {
			const user = userEvent.setup();
			const update = vi
				.spyOn(API.experimental, "updateChat")
				.mockResolvedValue(undefined);
			renderSidebar(
				[
					buildChat({
						id: "c1",
						title: "Free chat",
						organization_id: mockBillingProject.organization_id,
					}),
				],
				[mockBillingProject],
			);
			await user.click(
				await screen.findByRole("button", { name: "Collapse Pinned section" }),
			);
			const pinnedToggle = screen.getByRole("button", {
				name: "Expand Pinned section",
			});
			const chatsHeading = screen.getByRole("heading", { name: "Chats" });
			const rowLink = screen.getByRole("link", { name: /Free chat/ });
			// The Billing folder renders only once the section opens.
			mockDragLayout((element) => {
				const billing = screen.queryByRole("link", { name: "Billing" });
				const held = [pinnedToggle, billing, chatsHeading].filter(
					(node) => node && element.contains(node),
				);
				if (held.length > 1) {
					return box(0, 600);
				}
				if (element.contains(pinnedToggle)) {
					return box(0, 50);
				}
				if (billing && element.contains(billing)) {
					return box(60, 40);
				}
				return element.contains(rowLink) ? box(240, 40) : box(0, 0);
			});
			return { user, update };
		};

		it("opens on a mouse drag over its header, so the drag reaches a folder", async () => {
			const { update } = await renderCollapsedPinned();

			await mouseDragRow("Free chat", 25, () => {
				fireEvent.pointerMove(document, {
					pointerId: 1,
					isPrimary: true,
					pointerType: "mouse",
					clientX: 10,
					clientY: 80,
				});
			});

			await waitFor(() =>
				expect(update).toHaveBeenCalledWith("c1", {
					project_id: mockBillingProject.id,
				}),
			);
		});

		it("lets a keyboard drag reach a folder through its header", async () => {
			const { user, update } = await renderCollapsedPinned();

			screen.getByRole("link", { description: DRAG_INSTRUCTIONS }).focus();
			await user.keyboard("[Space]");
			await user.keyboard("[ArrowUp]");
			await waitFor(() =>
				expect(screen.getByRole("status")).toHaveTextContent(
					"Chat Free chat is over Pinned.",
				),
			);
			await user.keyboard("[ArrowDown]");
			await waitFor(() =>
				expect(screen.getByRole("status")).toHaveTextContent(
					"Chat Free chat is over project Billing.",
				),
			);
			await user.keyboard("[Space]");

			await waitFor(() =>
				expect(update).toHaveBeenCalledWith("c1", {
					project_id: mockBillingProject.id,
				}),
			);
		});
	});

	// The chat link is the drag handle, so the row wrapper adds no tab stop
	// and Enter opens the chat instead of picking it up.
	it("opens the next chat with Tab and Enter", async () => {
		const user = userEvent.setup();
		server.use(
			http.get("/api/experimental/chats/projects", () => HttpResponse.json([])),
		);
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({ id: "c1", title: "Fix invoice dates" }),
						buildChat({ id: "c2", title: "Draft release notes" }),
					]}
				/>
				<ProjectLocationProbe />
			</Wrapper>,
		);

		(await screen.findByRole("link", { name: /Fix invoice dates/ })).focus();
		// The first Tab stops on the row's actions button.
		await user.tab();
		await user.tab();
		await user.keyboard("[Enter]");

		await waitFor(() =>
			expect(screen.getByTestId("location-pathname")).toHaveTextContent(
				"/agents/c2",
			),
		);
	});

	// Subagent chats follow their root's project, so only the root row drags.
	it.each([
		{
			row: "Spawner chat",
			outcome: "moves",
			body: mockBillingProject.id,
		},
		{
			row: "Simple task",
			outcome: "moves nothing",
			body: undefined,
		},
	])("$outcome on a mouse drag of $row", async ({ row, body }) => {
		const user = userEvent.setup();
		const child = buildChat({
			id: "c2",
			title: "Simple task",
			parent_chat_id: "c1",
			organization_id: mockBillingProject.organization_id,
		});
		renderSidebar(
			[
				buildChat({
					id: "c1",
					title: "Spawner chat",
					organization_id: mockBillingProject.organization_id,
					children: [child],
				}),
			],
			[mockBillingProject, mockOpsProject],
		);
		await user.click(await screen.findByRole("button", { name: "Expand" }));

		expect(await dragRowOntoBilling(row)).toEqual(
			body ? [["c1", { project_id: body }]] : [],
		);
	});
});

describe("ChatsSidebar pinned reordering", () => {
	const mockOpsProject = {
		...MockChatProject,
		id: "ops",
		organization_id: MockOrganization2.id,
	};

	beforeEach(stubDragDom);

	const ROW_HEIGHT = 40;

	// dnd-kit's keyboard sensor picks the drop target from measured rects, so
	// the rows stack in document order and ArrowDown reaches the next row.
	const layoutSortableRows = (
		rows = screen.getAllByRole("link", { description: DRAG_INSTRUCTIONS }),
	) => {
		mockDragLayout((element) => {
			const held = rows.filter((row) => element.contains(row));
			if (held.length > 1) {
				return DOMRect.fromRect({ width: 300, height: 600 });
			}
			const index = held.length === 1 ? rows.indexOf(held[0]) : -1;
			const top = index === -1 ? 0 : index * ROW_HEIGHT;
			const height = index === -1 ? 0 : ROW_HEIGHT;
			return DOMRect.fromRect({ x: 0, y: top, width: 300, height });
		});
		return rows;
	};

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it.each([false, true])(
		"reorders only the viewer's own pinned chats (failure: %s)",
		async (fails) => {
			const user = userEvent.setup();
			const update = vi.spyOn(API.experimental, "updateChat");
			const errorToast = vi.spyOn(toast, "error");
			if (fails) {
				update.mockRejectedValue(new Error("Reorder rejected"));
			} else {
				update.mockResolvedValue(undefined);
			}
			render(
				<Wrapper>
					<ChatsSidebar
						{...defaultProps}
						chats={[
							buildChat({
								id: "shared-chat-pinned-by-owner",
								title: "Shared chat pinned by its owner",
								owner_id: "sharing-user-id",
								shared: true,
								pin_order: 1,
							}),
							buildChat({
								id: "own-first",
								title: "Own first pinned chat",
								pin_order: 1,
							}),
							buildChat({
								id: "own-second",
								title: "Own second pinned chat",
								pin_order: 2,
							}),
						]}
					/>
				</Wrapper>,
			);

			const sortableRows = layoutSortableRows();

			sortableRows[0].focus();
			await user.keyboard("[Space]");
			await user.keyboard("[ArrowDown]");
			await waitFor(() =>
				expect(screen.getByRole("status")).toHaveTextContent(
					"Chat Own first pinned chat is at position 2 of 2.",
				),
			);
			// dnd-kit moves the dragged pin's element, which drops its focus.
			await waitFor(() => expect(sortableRows[0]).toHaveFocus());
			await user.keyboard("[Space]");

			await waitFor(() =>
				expect(update).toHaveBeenCalledWith("own-first", { pin_order: 2 }),
			);
			expect(update).toHaveBeenCalledTimes(1);
			if (fails) {
				await waitFor(() =>
					expect(errorToast).toHaveBeenCalledWith("Reorder rejected"),
				);
			}
		},
	);

	it("reorders pinned projects apart from pinned chats, by their full names", async () => {
		const user = userEvent.setup();
		const launchName = `Launch (${MockDefaultOrganization.display_name})`;
		const orders: unknown[] = [];
		server.use(
			http.get("/api/experimental/chats/projects", () =>
				HttpResponse.json([MockChatProject, mockOpsProject]),
			),
			http.put(
				"/api/experimental/chats/projects/pins/order",
				async ({ request }) => {
					orders.push(await request.json());
					return new HttpResponse(null, { status: 204 });
				},
			),
		);
		render(
			<Wrapper organizations={[MockDefaultOrganization, MockOrganization2]}>
				<ChatsSidebar
					{...defaultProps}
					chats={[buildChat({ id: "pinned", title: "Pinned", pin_order: 1 })]}
				/>
			</Wrapper>,
		);

		const launch = await screen.findByRole("link", { name: launchName });
		layoutSortableRows([
			launch,
			screen.getByRole("link", { name: /My Organization 2/ }),
		]);
		launch.focus();
		await user.keyboard("[Space]");
		await user.keyboard("[ArrowDown]");
		await waitFor(() =>
			expect(screen.getByRole("status")).toHaveTextContent(
				`Project ${launchName} is at position 2 of 2.`,
			),
		);
		await waitFor(() => expect(launch).toHaveFocus());
		await user.keyboard("[Space]");

		await waitFor(() =>
			expect(orders).toEqual([
				{ project_ids: [mockOpsProject.id, MockChatProject.id] },
			]),
		);
	});

	it.each([
		{ organization: MockDefaultOrganization, action: "Move down" },
		{ organization: MockOrganization2, action: "Move up" },
	])(
		"$action on a pinned project reorders the projects without dragging",
		async ({ organization, action }) => {
			const user = userEvent.setup();
			const orders: unknown[] = [];
			server.use(
				http.get("/api/experimental/chats/projects", () =>
					HttpResponse.json([MockChatProject, mockOpsProject]),
				),
				http.put(
					"/api/experimental/chats/projects/pins/order",
					async ({ request }) => {
						orders.push(await request.json());
						return new HttpResponse(null, { status: 204 });
					},
				),
			);
			render(
				<Wrapper organizations={[MockDefaultOrganization, MockOrganization2]}>
					<ChatsSidebar {...defaultProps} />
				</Wrapper>,
			);

			await user.click(
				await screen.findByRole("button", {
					name: `Open project actions for Launch (${organization.display_name})`,
				}),
			);
			await user.click(await screen.findByRole("menuitem", { name: action }));

			await waitFor(() =>
				expect(orders).toEqual([
					{ project_ids: [mockOpsProject.id, MockChatProject.id] },
				]),
			);
		},
	);

	it.each([
		{
			id: "top",
			title: "Top pin",
			action: "Move down",
			order: 2,
		},
		{
			id: "bottom",
			title: "Bottom pin",
			action: "Move up",
			order: 1,
		},
	])(
		"$action on $title reorders the pins without dragging",
		async ({ id, title, action, order }) => {
			const user = userEvent.setup();
			const update = vi
				.spyOn(API.experimental, "updateChat")
				.mockResolvedValue(undefined);
			render(
				<Wrapper>
					<ChatsSidebar
						{...defaultProps}
						chats={[
							buildChat({ id: "top", title: "Top pin", pin_order: 1 }),
							buildChat({ id: "bottom", title: "Bottom pin", pin_order: 2 }),
						]}
					/>
				</Wrapper>,
			);

			await user.click(
				screen.getByRole("button", { name: `Open actions for ${title}` }),
			);
			const item = await screen.findByRole("menuitem", { name: action });
			await user.click(item);

			await waitFor(() =>
				expect(update).toHaveBeenCalledWith(id, { pin_order: order }),
			);
		},
	);
});

type MenuUser = ReturnType<typeof userEvent.setup>;

const openFilterMenu = async (user: MenuUser) => {
	await user.click(screen.getByRole("button", { name: "Filter agents" }));
};

// Every element reports a zero-size rect in jsdom, so Radix's pointer grace
// area closes a submenu as soon as user-event moves the pointer into it.
// Keyboard navigation drives the same selection path, and the real pointer
// path is covered by the FilterPopover stories.
const focusMenuItem = async (
	user: MenuUser,
	role: "menuitem" | "menuitemcheckbox" | "menuitemradio",
	name: string | RegExp,
) => {
	const item = await screen.findByRole(role, { name });
	for (let step = 0; step < 16 && document.activeElement !== item; step++) {
		await user.keyboard("{ArrowDown}");
	}
	expect(item).toHaveFocus();
};

const selectSubmenuItem = async (
	user: MenuUser,
	submenu: string | RegExp,
	role: "menuitem" | "menuitemcheckbox",
	name: string,
) => {
	await focusMenuItem(user, "menuitem", submenu);
	await user.keyboard("{ArrowRight}");
	await focusMenuItem(user, role, name);
	await user.keyboard("{Enter}");
};

const toggleSubmenuOption = async (
	user: MenuUser,
	submenu: string | RegExp,
	name: string,
) => {
	await openFilterMenu(user);
	await selectSubmenuItem(user, submenu, "menuitemcheckbox", name);
	await user.keyboard("{Escape}{Escape}");
};

describe("ChatsSidebar filters", () => {
	it.each([
		["active", "Archived", "archived"],
		["archived", "Active", "active"],
	] as const)(
		"switches from %s to %s chats",
		async (initialStatus, label, archiveStatus) => {
			const user = userEvent.setup();
			const onSidebarFiltersChange = vi.fn();

			render(
				<Wrapper>
					<ChatsSidebar
						{...defaultProps}
						sidebarFilters={{
							...defaultSidebarFilters,
							archiveStatus: initialStatus,
						}}
						onSidebarFiltersChange={onSidebarFiltersChange}
					/>
				</Wrapper>,
			);

			await user.click(screen.getByRole("button", { name: "Filter agents" }));
			await user.click(
				await screen.findByRole("menuitemradio", { name: label }),
			);

			expect(onSidebarFiltersChange).toHaveBeenCalledWith({
				...defaultSidebarFilters,
				archiveStatus,
			});
		},
	);

	it("clears only result filters when applied filters return no agents", async () => {
		const user = userEvent.setup();
		const onSidebarFiltersChange = vi.fn();
		const sidebarFilters: AgentSidebarFilters = {
			...defaultSidebarFilters,
			archiveStatus: "archived",
			groupBy: "chat_status",
			prStatuses: ["draft"],
			chatStatuses: ["running"],
			sources: ["shared_with_me"],
		};

		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[]}
					sidebarFilters={sidebarFilters}
					onSidebarFiltersChange={onSidebarFiltersChange}
				/>
			</Wrapper>,
		);

		expect(
			screen.getByRole("button", { name: "Filter agents" }),
		).toBeInTheDocument();
		expect(
			screen.getByText("No chats match these filters"),
		).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Clear filters" }));

		expect(onSidebarFiltersChange).toHaveBeenCalledWith({
			...sidebarFilters,
			prStatuses: [],
			chatStatuses: defaultSidebarFilters.chatStatuses,
			sources: ["created_by_me"],
		});
	});

	it("applies source filters", async () => {
		const user = userEvent.setup();
		const onSidebarFiltersChange = vi.fn();

		const { rerender } = render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					sidebarFilters={defaultSidebarFilters}
					onSidebarFiltersChange={onSidebarFiltersChange}
				/>
			</Wrapper>,
		);

		await toggleSubmenuOption(user, "Source", "Shared with me");

		expect(onSidebarFiltersChange).toHaveBeenLastCalledWith({
			...defaultSidebarFilters,
			sources: ["created_by_me", "shared_with_me"],
		});

		rerender(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					sidebarFilters={{
						...defaultSidebarFilters,
						sources: ["created_by_me", "shared_with_me"],
					}}
					onSidebarFiltersChange={onSidebarFiltersChange}
				/>
			</Wrapper>,
		);

		await toggleSubmenuOption(user, "Source", "Created by me");

		expect(onSidebarFiltersChange).toHaveBeenLastCalledWith({
			...defaultSidebarFilters,
			sources: ["shared_with_me"],
		});
	});

	it("resets a filter subset when its last option is cleared", async () => {
		const user = userEvent.setup();
		const onSidebarFiltersChange = vi.fn();
		const sidebarFilters: AgentSidebarFilters = {
			...defaultSidebarFilters,
			chatStatuses: ["running"],
			sources: ["shared_with_me"],
		};

		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					sidebarFilters={sidebarFilters}
					onSidebarFiltersChange={onSidebarFiltersChange}
				/>
			</Wrapper>,
		);

		await toggleSubmenuOption(user, "Chat status", "Working");
		await toggleSubmenuOption(user, /Source/, "Shared with me");

		expect(onSidebarFiltersChange).toHaveBeenNthCalledWith(1, {
			...sidebarFilters,
			chatStatuses: defaultSidebarFilters.chatStatuses,
		});
		expect(onSidebarFiltersChange).toHaveBeenNthCalledWith(2, {
			...sidebarFilters,
			sources: defaultSidebarFilters.sources,
		});
	});

	it("applies the unread checkbox", async () => {
		const user = userEvent.setup();
		const onSidebarFiltersChange = vi.fn();

		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					sidebarFilters={defaultSidebarFilters}
					onSidebarFiltersChange={onSidebarFiltersChange}
				/>
			</Wrapper>,
		);

		await user.click(screen.getByRole("button", { name: "Filter agents" }));
		await user.click(
			await screen.findByRole("menuitemcheckbox", { name: "Unread" }),
		);

		expect(onSidebarFiltersChange).toHaveBeenCalledWith({
			...defaultSidebarFilters,
			unread: true,
		});
	});

	it("clears every sidebar filter from the menu", async () => {
		const user = userEvent.setup();
		const onSidebarFiltersChange = vi.fn();

		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					sidebarFilters={{
						...defaultSidebarFilters,
						archiveStatus: "archived",
						groupBy: "chat_status",
						prStatuses: ["draft"],
					}}
					onSidebarFiltersChange={onSidebarFiltersChange}
				/>
			</Wrapper>,
		);

		await user.click(screen.getByRole("button", { name: "Filter agents" }));
		await user.click(
			await screen.findByRole("menuitem", { name: "Reset filters" }),
		);

		expect(onSidebarFiltersChange).toHaveBeenCalledWith({
			...defaultSidebarFilters,
			groupBy: "chat_status",
		});
	});

	it("groups unpinned chats by chat status", () => {
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "attention-chat",
							title: "Needs action",
							status: "requires_action",
						}),
						buildChat({
							id: "error-chat",
							title: "Failed chat",
							status: "error",
						}),
						buildChat({
							id: "working-chat",
							title: "Working chat",
							status: "running",
						}),
						buildChat({
							id: "interrupting-chat",
							title: "Interrupting chat",
							status: "interrupting",
						}),
						buildChat({
							id: "idle-chat",
							title: "Idle chat",
							status: "waiting",
						}),
						buildChat({
							id: "paused-chat",
							title: "Paused chat",
							status: "paused",
						}),
					]}
					sidebarFilters={{
						...defaultSidebarFilters,
						groupBy: "chat_status",
					}}
				/>
			</Wrapper>,
		);

		const attentionSection = screen.getByTestId(
			"agents-section-toggle-Requires-action",
		);
		const errorSection = screen.getByTestId("agents-section-toggle-Error");
		const workingSection = screen.getByTestId("agents-section-toggle-Working");
		const interruptingSection = screen.getByTestId(
			"agents-section-toggle-Interrupting",
		);
		const idleSection = screen.getByTestId("agents-section-toggle-Idle");
		const attentionNode = screen.getByTestId("agents-tree-node-attention-chat");
		const errorNode = screen.getByTestId("agents-tree-node-error-chat");
		const workingNode = screen.getByTestId("agents-tree-node-working-chat");
		const interruptingNode = screen.getByTestId(
			"agents-tree-node-interrupting-chat",
		);
		const idleNode = screen.getByTestId("agents-tree-node-idle-chat");
		const pausedSection = screen.getByTestId("agents-section-toggle-Paused");
		const pausedNode = screen.getByTestId("agents-tree-node-paused-chat");

		expect(
			screen.queryByTestId("agents-section-toggle-Today"),
		).not.toBeInTheDocument();
		for (const [before, after] of [
			[attentionSection, attentionNode],
			[attentionNode, errorSection],
			[errorSection, errorNode],
			[errorNode, workingSection],
			[workingSection, workingNode],
			[workingNode, interruptingSection],
			[interruptingSection, interruptingNode],
			[interruptingNode, idleSection],
			[idleSection, idleNode],
			[idleNode, pausedSection],
			[pausedSection, pausedNode],
		] as const) {
			expect(
				before.compareDocumentPosition(after) &
					Node.DOCUMENT_POSITION_FOLLOWING,
			).toBeTruthy();
		}
	});
});

describe("ChatsSidebar load-more behavior", () => {
	beforeEach(() => {
		observerCallback = null;
		observeCount = 0;
		vi.stubGlobal("IntersectionObserver", MockIntersectionObserver);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("calls onLoadMore when the sentinel becomes visible", () => {
		const onLoadMore = vi.fn();
		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} hasNextPage onLoadMore={onLoadMore} />
			</Wrapper>,
		);

		act(() => {
			observerCallback?.([{ isIntersecting: true }]);
		});

		expect(onLoadMore).toHaveBeenCalledTimes(1);
	});

	it("does NOT call onLoadMore when isFetchingNextPage is true", () => {
		const onLoadMore = vi.fn();
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					hasNextPage
					onLoadMore={onLoadMore}
					isFetchingNextPage
				/>
			</Wrapper>,
		);

		act(() => {
			observerCallback?.([{ isIntersecting: true }]);
		});

		expect(onLoadMore).not.toHaveBeenCalled();
	});

	it("does NOT recreate the observer when re-rendered with a new onLoadMore reference", () => {
		const onLoadMore1 = vi.fn();
		const { rerender } = render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} hasNextPage onLoadMore={onLoadMore1} />
			</Wrapper>,
		);

		const countAfterMount = observeCount;

		// Re-render with a brand-new function reference, which was the
		// original bug trigger.
		const onLoadMore2 = vi.fn();
		rerender(
			<Wrapper>
				<ChatsSidebar {...defaultProps} hasNextPage onLoadMore={onLoadMore2} />
			</Wrapper>,
		);

		// The observer should NOT have been torn down and recreated.
		expect(observeCount).toBe(countAfterMount);

		// The new callback should still be the one invoked.
		act(() => {
			observerCallback?.([{ isIntersecting: true }]);
		});
		expect(onLoadMore1).not.toHaveBeenCalled();
		expect(onLoadMore2).toHaveBeenCalledTimes(1);
	});

	it("does NOT spam onLoadMore across multiple re-renders", () => {
		const onLoadMore = vi.fn();
		const { rerender } = render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} hasNextPage onLoadMore={onLoadMore} />
			</Wrapper>,
		);

		// Sentinel becomes visible once.
		act(() => {
			observerCallback?.([{ isIntersecting: true }]);
		});
		expect(onLoadMore).toHaveBeenCalledTimes(1);

		// Parent re-renders many times with new inline arrow callbacks
		// (the pattern that caused the original bug).
		for (let i = 0; i < 10; i++) {
			rerender(
				<Wrapper>
					<ChatsSidebar
						{...defaultProps}
						hasNextPage
						onLoadMore={() => onLoadMore()}
					/>
				</Wrapper>,
			);
		}

		// Re-renders alone should NOT trigger additional onLoadMore calls;
		// only a new IntersectionObserver entry should.
		expect(onLoadMore).toHaveBeenCalledTimes(1);
	});

	it("resumes loading after isFetchingNextPage goes from true to false", () => {
		const onLoadMore = vi.fn();
		const { rerender } = render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					hasNextPage
					onLoadMore={onLoadMore}
					isFetchingNextPage
				/>
			</Wrapper>,
		);

		// Blocked while fetching.
		act(() => {
			observerCallback?.([{ isIntersecting: true }]);
		});
		expect(onLoadMore).not.toHaveBeenCalled();

		// Fetch completes.
		rerender(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					hasNextPage
					onLoadMore={onLoadMore}
					isFetchingNextPage={false}
				/>
			</Wrapper>,
		);

		// Observer fires again while sentinel is still visible.
		act(() => {
			observerCallback?.([{ isIntersecting: true }]);
		});
		expect(onLoadMore).toHaveBeenCalledTimes(1);
	});

	it("recreates the observer when isFetchingNextPage transitions to false so visible sentinels re-trigger", () => {
		const onLoadMore = vi.fn();
		const { rerender } = render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					hasNextPage
					onLoadMore={onLoadMore}
					isFetchingNextPage={false}
				/>
			</Wrapper>,
		);

		const countAfterMount = observeCount;
		expect(countAfterMount).toBe(1);

		// Start fetching, observer is torn down.
		rerender(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					hasNextPage
					onLoadMore={onLoadMore}
					isFetchingNextPage
				/>
			</Wrapper>,
		);

		// Fetch completes, a fresh observer is created, firing
		// an initial entry that detects the still-visible sentinel.
		rerender(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					hasNextPage
					onLoadMore={onLoadMore}
					isFetchingNextPage={false}
				/>
			</Wrapper>,
		);

		expect(observeCount).toBe(countAfterMount + 1);
	});

	it("does NOT render the sentinel when hasNextPage is false", () => {
		const onLoadMore = vi.fn();
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					hasNextPage={false}
					onLoadMore={onLoadMore}
				/>
			</Wrapper>,
		);

		// No observer should have been created since the sentinel
		// is not rendered.
		expect(observeCount).toBe(0);
	});
});

describe("ChatsSidebar pull requests", () => {
	const mockMultiPRChat = buildChat({
		id: "multi-pr",
		title: "Multiple pull requests",
		diff_statuses: [
			{
				...MockChatDiffStatus,
				chat_id: "multi-pr",
				git_branch: "feat/one",
				url: "https://github.com/coder/coder/pull/1",
				pr_number: 1,
				pull_request_state: "open",
				pull_request_title: "feat: add login page",
			},
			{
				...MockChatDiffStatus,
				chat_id: "multi-pr",
				git_branch: "feat/two",
				url: "https://github.com/coder/coder/pull/2",
				pr_number: 2,
				pull_request_state: "merged",
				pull_request_title: "feat: add login tests",
			},
		],
	});

	it("announces the pull request state when the chat tracks one pull request", () => {
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "one-pr",
							title: "One pull request",
							diff_statuses: [
								{
									...MockChatDiffStatus,
									chat_id: "one-pr",
									url: "https://github.com/coder/coder/pull/1",
									pull_request_state: "open",
									pull_request_title: "",
									additions: 0,
									deletions: 0,
									changed_files: 0,
								},
							],
						}),
					]}
				/>
			</Wrapper>,
		);

		expect(
			screen.getByRole("img", { name: /pull request/i }),
		).toHaveAccessibleName("Pull request open");
	});

	it("announces the tracked pull request count when the chat tracks several", () => {
		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} chats={[mockMultiPRChat]} />
			</Wrapper>,
		);

		// The count and the glyph are one named image, so the link
		// does not announce the count twice.
		expect(
			screen.getByRole("img", { name: /pull request/i }),
		).toHaveAccessibleName("2 pull requests");
		const link = screen.getByRole("link", {
			name: /multiple pull requests/i,
		});
		expect(link).toHaveAccessibleName(
			/Multiple pull requests.*2 pull requests/,
		);
		expect(link).not.toHaveAccessibleName(/2 pull requests.*2 pull requests/);
	});

	it("links every pull request from the actions menu of a multi-PR chat", async () => {
		const user = userEvent.setup();

		render(
			<Wrapper>
				<ChatsSidebar {...defaultProps} chats={[mockMultiPRChat]} />
			</Wrapper>,
		);

		await user.click(
			screen.getByRole("button", {
				name: "Open actions for Multiple pull requests",
			}),
		);
		await user.click(await screen.findByRole("menuitem", { name: "2 PRs" }));

		const links = await screen.findAllByRole("menuitem", { name: /PR #/ });
		expect(links.map((link) => link.getAttribute("href"))).toEqual([
			"https://github.com/coder/coder/pull/1",
			"https://github.com/coder/coder/pull/2",
		]);
		expect(links[1]).toHaveAccessibleName(/Pull request merged/);
	});

	it("leaves pull requests without a URL out of the actions menu", async () => {
		const user = userEvent.setup();

		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "unlinked-pr",
							title: "Unlinked pull request",
							diff_statuses: [
								{
									...MockChatDiffStatus,
									chat_id: "unlinked-pr",
									git_branch: "feat/one",
									url: "https://github.com/coder/coder/pull/1",
									pr_number: 1,
								},
								{
									...MockChatDiffStatus,
									chat_id: "unlinked-pr",
									git_branch: "feat/two",
									url: "",
									pr_number: 2,
								},
							],
						}),
					]}
				/>
			</Wrapper>,
		);

		await user.click(
			screen.getByRole("button", {
				name: "Open actions for Unlinked pull request",
			}),
		);

		// One linkable PR is left, so the menu links it directly.
		expect(
			await screen.findByRole("menuitem", { name: /PR #1/ }),
		).toHaveAttribute("href", "https://github.com/coder/coder/pull/1");
	});

	it("links the pull request for viewers of a shared chat", async () => {
		const user = userEvent.setup();

		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "shared-pr",
							title: "Shared pull request",
							owner_id: "sharing-user",
							diff_statuses: [
								{
									...MockChatDiffStatus,
									chat_id: "shared-pr",
									url: "https://github.com/coder/coder/pull/7",
									pr_number: 7,
								},
							],
						}),
					]}
				/>
			</Wrapper>,
		);

		await user.click(
			screen.getByRole("button", {
				name: "Open actions for Shared pull request",
			}),
		);

		expect(
			await screen.findByRole("menuitem", { name: /PR #7/ }),
		).toHaveAttribute("href", "https://github.com/coder/coder/pull/7");
	});
});

describe("ChatsSidebar settings", () => {
	it("opens Manage agents for an organization model admin", async () => {
		const user = userEvent.setup();
		render(
			<Wrapper initialEntry="/agents/settings/general">
				<ChatsSidebar
					{...defaultProps}
					isAdmin={false}
					canManageAgentSettings
				/>
				<ProjectLocationProbe />
			</Wrapper>,
		);

		await user.click(screen.getByRole("link", { name: "Manage agents" }));
		await waitFor(() =>
			expect(screen.getByTestId("location-pathname").textContent).toBe(
				"/ai/settings/coder-agents",
			),
		);
	});
});

describe("ChatsSidebar subtitles", () => {
	const modelConfigs: TypesGen.ChatModel[] = [
		{
			...MockChatModel,
			id: "model-1",
			model: "gpt-4o",
			display_name: "GPT-4o",
			created_at: oneWeekAgo,
			updated_at: oneWeekAgo,
		},
	];

	it("shows the last turn summary when present and no error exists", () => {
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "summary-chat",
							title: "Summary chat",
							last_turn_summary: "Updated the Terraform template",
						}),
					]}
					modelConfigs={modelConfigs}
				/>
			</Wrapper>,
		);

		expect(
			screen.getByText("Updated the Terraform template"),
		).toBeInTheDocument();
		expect(screen.queryByText("GPT-4o")).not.toBeInTheDocument();
	});

	it("shows the error when both error and last turn summary exist", () => {
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "summary-error-chat",
							title: "Summary error chat",
							status: "error",
							last_error: {
								message: "Workspace startup failed",
								retryable: false,
							},
							last_turn_summary: "Provisioned a workspace",
						}),
					]}
					modelConfigs={modelConfigs}
				/>
			</Wrapper>,
		);

		expect(screen.getByText("Workspace startup failed")).toBeInTheDocument();
		expect(
			screen.queryByText("Provisioned a workspace"),
		).not.toBeInTheDocument();
	});

	it("falls back to the model name when no last turn summary exists", () => {
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "model-fallback-chat",
							title: "Model fallback chat",
						}),
					]}
					modelConfigs={modelConfigs}
				/>
			</Wrapper>,
		);

		expect(screen.getByText("GPT-4o")).toBeInTheDocument();
	});

	it("falls back to the model name when the last turn summary is blank", () => {
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "blank-summary-chat",
							title: "Blank summary chat",
							last_turn_summary: "   ",
						}),
					]}
					modelConfigs={modelConfigs}
				/>
			</Wrapper>,
		);

		expect(screen.getByText("GPT-4o")).toBeInTheDocument();
	});

	it("suppresses the stale last turn summary after streaming until a fresh summary arrives", () => {
		const initialSummary = "Added Docker and Terraform validation";
		const freshSummary = "Validated provider configs and exited cleanly";
		const { rerender } = render(
			<Wrapper>
				<ChatWithTurnSummary
					chats={[
						buildChat({
							id: "chat-stale-summary",
							title: "Update workspace template",
							status: "running",
							last_turn_summary: initialSummary,
						}),
					]}
					modelConfigs={modelConfigs}
				/>
			</Wrapper>,
		);

		expect(screen.getByText("GPT-4o streaming…").textContent).toBe(
			"GPT-4o streaming…",
		);

		rerender(
			<Wrapper>
				<ChatWithTurnSummary
					chats={[
						buildChat({
							id: "chat-stale-summary",
							title: "Update workspace template",
							status: "waiting",
							last_turn_summary: initialSummary,
						}),
					]}
					modelConfigs={modelConfigs}
				/>
			</Wrapper>,
		);

		expect(screen.queryByText("GPT-4o streaming…")).toBeNull();
		expect(screen.queryByText(initialSummary)).toBeNull();
		expect(screen.getByText("GPT-4o").textContent).toBe("GPT-4o");

		rerender(
			<Wrapper>
				<ChatWithTurnSummary
					chats={[
						buildChat({
							id: "chat-stale-summary",
							title: "Update workspace template",
							status: "waiting",
							last_turn_summary: freshSummary,
						}),
					]}
					modelConfigs={modelConfigs}
				/>
			</Wrapper>,
		);

		expect(screen.getByText(freshSummary).textContent).toBe(freshSummary);
	});
});

describe("ChatsSidebar read state actions", () => {
	afterEach(() => vi.restoreAllMocks());

	it.each([
		{ action: "Mark as read", read: true, fails: false },
		{ action: "Mark as unread", read: false, fails: false },
		{ action: "Mark as read", read: true, fails: true },
		{ action: "Mark as unread", read: false, fails: true },
	])(
		"$action persists the read state (failure: $fails)",
		async ({ action, read, fails }) => {
			const user = userEvent.setup();
			const update = vi.spyOn(API.experimental, "updateChat");
			const errorToast = vi.spyOn(toast, "error");
			const getSummaries = vi
				.spyOn(API.experimental, "getChatProjectSummaries")
				.mockResolvedValue([]);
			if (fails) {
				update.mockRejectedValue(new Error("Read state rejected"));
			} else {
				update.mockResolvedValue(undefined);
			}
			render(
				<Wrapper>
					<ChatsSidebar
						{...defaultProps}
						chats={[
							buildChat({
								id: "read-state-chat",
								title: "Read state chat",
								has_unread: read,
							}),
						]}
					/>
				</Wrapper>,
			);
			await waitFor(() => expect(getSummaries).toHaveBeenCalledTimes(1));
			await user.click(
				screen.getByRole("button", {
					name: "Open actions for Read state chat",
				}),
			);
			await user.click(await screen.findByRole("menuitem", { name: action }));
			await waitFor(() =>
				expect(update).toHaveBeenCalledWith("read-state-chat", { read }),
			);
			if (fails) {
				await waitFor(() =>
					expect(errorToast).toHaveBeenCalledWith("Read state rejected"),
				);
			} else {
				// The chat's project counts its unread chats.
				await waitFor(() => expect(getSummaries).toHaveBeenCalledTimes(2));
			}
		},
	);
});

describe("ChatsSidebar copy actions", () => {
	afterEach(() => vi.restoreAllMocks());

	// Radix submenu items do not react to userEvent clicks in jsdom, so the
	// selection itself uses fireEvent.
	const openCopySubmenu = async (
		user: ReturnType<typeof userEvent.setup>,
		title: string,
	) => {
		await user.click(
			screen.getByRole("button", { name: `Open actions for ${title}` }),
		);
		await user.click(await screen.findByRole("menuitem", { name: "Copy" }));
	};

	it.each(["dropdown", "context"])(
		"copies the chat ID directly from the %s menu without a branch",
		async (menu) => {
			// userEvent.setup() swaps in its own clipboard stub, so the spy has to
			// come after it.
			const user = userEvent.setup();
			const writeText = vi
				.spyOn(navigator.clipboard, "writeText")
				.mockResolvedValue();
			const successToast = vi.spyOn(toast, "success");
			render(
				<Wrapper>
					<ChatsSidebar
						{...defaultProps}
						chats={[buildChat({ id: "copy-chat", title: "Copy chat" })]}
					/>
				</Wrapper>,
			);

			if (menu === "dropdown") {
				await user.click(
					screen.getByRole("button", { name: "Open actions for Copy chat" }),
				);
			} else {
				await user.pointer({
					target: screen.getByTestId("agents-tree-node-copy-chat"),
					keys: "[MouseRight]",
				});
			}
			await user.click(
				await screen.findByRole("menuitem", { name: "Copy ID" }),
			);

			await waitFor(() => {
				expect(writeText).toHaveBeenCalledWith("copy-chat");
			});
			await waitFor(() => {
				expect(successToast).toHaveBeenCalledWith(
					"Chat ID copied to clipboard.",
				);
			});
		},
	);

	it.each([
		["Copy ID", "branch-chat", "Chat ID copied to clipboard."],
		["Copy branch", "jakehwll/copy-branch", "Branch name copied to clipboard."],
	])(
		"copies %s from the submenu when a branch is available",
		async (label, value, message) => {
			const user = userEvent.setup();
			const writeText = vi
				.spyOn(navigator.clipboard, "writeText")
				.mockResolvedValue();
			const successToast = vi.spyOn(toast, "success");
			render(
				<Wrapper>
					<ChatsSidebar
						{...defaultProps}
						chats={[
							buildChat({
								id: "branch-chat",
								title: "Branch chat",
								diff_status: {
									chat_id: "branch-chat",
									pull_request_title: "",
									pull_request_draft: false,
									changes_requested: false,
									additions: 0,
									deletions: 0,
									changed_files: 0,
									head_branch: "jakehwll/copy-branch",
								},
							}),
						]}
					/>
				</Wrapper>,
			);

			await openCopySubmenu(user, "Branch chat");
			fireEvent.click(await screen.findByRole("menuitem", { name: label }));

			await waitFor(() => {
				expect(writeText).toHaveBeenCalledWith(value);
			});
			await waitFor(() => {
				expect(successToast).toHaveBeenCalledWith(message);
			});
		},
	);

	it("copies the ID of a chat the user does not own", async () => {
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[
						buildChat({
							id: "shared-copy-chat",
							title: "Shared copy chat",
							owner_id: "sharing-user-id",
							shared: true,
						}),
					]}
				/>
			</Wrapper>,
		);

		await user.click(
			screen.getByRole("button", { name: "Open actions for Shared copy chat" }),
		);
		await user.click(await screen.findByRole("menuitem", { name: "Copy ID" }));

		await waitFor(() => {
			expect(writeText).toHaveBeenCalledWith("shared-copy-chat");
		});
	});

	it("shows only the error toast when copying fails", async () => {
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockRejectedValue(new Error("Clipboard unavailable"));
		const successToast = vi.spyOn(toast, "success");
		const errorToast = vi.spyOn(toast, "error");
		vi.spyOn(console, "error").mockImplementation(() => {});
		render(
			<Wrapper>
				<ChatsSidebar
					{...defaultProps}
					chats={[buildChat({ id: "failed-copy-chat", title: "Failed copy" })]}
				/>
			</Wrapper>,
		);

		await user.click(
			screen.getByRole("button", { name: "Open actions for Failed copy" }),
		);
		await user.click(await screen.findByRole("menuitem", { name: "Copy ID" }));

		await waitFor(() => {
			expect(errorToast).toHaveBeenCalledWith(COPY_FAILED_MESSAGE);
		});
		expect(writeText).toHaveBeenCalledWith("failed-copy-chat");
		expect(successToast).not.toHaveBeenCalled();
	});
});

describe("ChatsSidebar rename dialog", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	const openRename = async (
		user: ReturnType<typeof userEvent.setup>,
		title: string,
	) => {
		await user.click(
			screen.getByRole("button", { name: `Open actions for ${title}` }),
		);
		await user.click(
			await screen.findByRole("menuitem", { name: "Rename chat" }),
		);
		const input = await screen.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		await waitFor(() => expect(input).toHaveFocus());
		return input;
	};

	it("prefills and selects the current title, submits the new title, and closes", async () => {
		const user = userEvent.setup();
		const onRenameTitle = vi.fn(async () => {});
		render(
			<Wrapper>
				<RenameChatGenerateFillsInput
					chats={[buildChat({ id: "rename-target", title: "Original title" })]}
					onRenameTitle={onRenameTitle}
				/>
			</Wrapper>,
		);

		await user.click(
			screen.getByRole("button", { name: "Open actions for Original title" }),
		);
		await user.click(
			await screen.findByRole("menuitem", { name: "Rename chat" }),
		);

		const input = await screen.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		await waitFor(() => {
			expect(input).toHaveValue("Original title");
			expect(input.selectionStart).toBe(0);
			expect(input.selectionEnd).toBe("Original title".length);
		});

		await user.clear(input);
		await user.type(input, "Renamed title");
		expect(input).toHaveValue("Renamed title");
		await user.click(screen.getByRole("button", { name: "Save" }));

		await waitFor(() => {
			expect(onRenameTitle).toHaveBeenCalledWith(
				"rename-target",
				"Renamed title",
			);
		});
		await waitFor(() => {
			expect(screen.queryByRole("heading", { name: "Rename chat" })).toBeNull();
		});
	});

	it("discards edits and skips onRenameTitle when cancelled", async () => {
		const user = userEvent.setup();
		const onRenameTitle = vi.fn(async () => {});
		render(
			<Wrapper>
				<RenameChatGenerateFillsInput
					chats={[buildChat({ id: "rename-cancel", title: "Keep me" })]}
					onRenameTitle={onRenameTitle}
				/>
			</Wrapper>,
		);

		const input = await openRename(user, "Keep me");
		await user.keyboard("Discarded edit");
		expect(input).toHaveValue("Discarded edit");
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		expect(await openRename(user, "Keep me")).toHaveValue("Keep me");
		await user.keyboard("Saved edit{Enter}");
		expect(onRenameTitle).toHaveBeenCalledExactlyOnceWith(
			"rename-cancel",
			"Saved edit",
		);
	});

	it("cancels animated title generation and restores the original title on reopen", async () => {
		const user = userEvent.setup();
		const generatedTitle =
			"AI suggested title for a complex workspace migration with focused follow up tasks";
		const onRenameTitle = vi.fn(async () => {});
		const onProposeTitle = vi.fn(async () => generatedTitle);
		render(
			<Wrapper>
				<RenameChatGenerateFillsInput
					chats={[
						buildChat({ id: "rename-generate-cancel", title: "Keep this one" }),
					]}
					onProposeTitle={onProposeTitle}
					onRenameTitle={onRenameTitle}
				/>
			</Wrapper>,
		);

		const input = await openRename(user, "Keep this one");
		vi.useFakeTimers({
			toFake: ["requestAnimationFrame", "cancelAnimationFrame", "performance"],
		});
		try {
			await user.click(screen.getByRole("button", { name: "Generate" }));
			act(() => {
				vi.advanceTimersToNextFrame();
			});
			expect(input.value).toMatch(/^A/);
			expect(input.value).not.toBe(generatedTitle);
			await user.click(screen.getByRole("button", { name: "Save" }));
			await user.click(screen.getByRole("button", { name: "Generate" }));
			expect(onProposeTitle).toHaveBeenCalledExactlyOnceWith(
				"rename-generate-cancel",
			);
			await user.click(screen.getByRole("button", { name: "Cancel" }));

			await user.click(
				screen.getByRole("button", { name: "Open actions for Keep this one" }),
			);
			await user.click(
				await screen.findByRole("menuitem", { name: "Rename chat" }),
			);
			const reopenedInput = await screen.findByRole("textbox", {
				name: "Chat title",
			});
			expect(reopenedInput).toHaveValue("Keep this one");
			act(() => {
				vi.advanceTimersToNextFrame();
			});
			expect(reopenedInput).toHaveValue("Keep this one");
		} finally {
			vi.useRealTimers();
		}
		await user.keyboard("Manual title{Enter}");
		expect(onRenameTitle).toHaveBeenCalledExactlyOnceWith(
			"rename-generate-cancel",
			"Manual title",
		);
	});

	it.each([
		{ title: "Chat A", id: "rename-generate-a" },
		{ title: "Chat B", id: "rename-generate-b" },
	])(
		"ignores a late title proposal for Chat A while editing $title",
		async ({ title, id }) => {
			const user = userEvent.setup();
			const deferred = createDeferred<string>();
			const onProposeTitle = vi.fn(() => deferred.promise);
			const onRenameTitle = vi.fn(async () => {});
			render(
				<Wrapper>
					<RenameChatGenerateFillsInput
						chats={[
							buildChat({ id: "rename-generate-a", title: "Chat A" }),
							buildChat({ id: "rename-generate-b", title: "Chat B" }),
						]}
						onRenameTitle={onRenameTitle}
						onProposeTitle={onProposeTitle}
					/>
				</Wrapper>,
			);

			await openRename(user, "Chat A");
			await user.click(screen.getByRole("button", { name: "Generate" }));
			expect(onProposeTitle).toHaveBeenCalledExactlyOnceWith(
				"rename-generate-a",
			);
			await user.click(screen.getByRole("button", { name: "Cancel" }));

			const input = await openRename(user, title);
			expect(input).toHaveValue(title);
			await user.paste("User edit");
			await act(async () => {
				deferred.resolve("Late suggestion");
				await deferred.promise;
			});
			expect(input).toHaveValue("User edit");
			await user.click(screen.getByRole("button", { name: "Save" }));
			expect(onRenameTitle).toHaveBeenCalledExactlyOnceWith(id, "User edit");
		},
	);
});

describe("ChatsSidebar archive actions status", () => {
	afterEach(() => vi.restoreAllMocks());

	it.each(["Archive agent", "Archive & delete workspace"])(
		"allows %s only when the chat and its subagents are idle",
		async (name) => {
			const user = userEvent.setup();
			const update = vi
				.spyOn(API.experimental, "updateChat")
				.mockResolvedValue(undefined);
			const lookup = vi.spyOn(API, "getWorkspace").mockResolvedValue({
				...MockWorkspace,
				id: "workspace-idle",
				created_at: "2000-01-01T00:00:00Z",
			});
			vi.spyOn(API, "getWorkspaceBuilds").mockResolvedValue([]);
			render(
				<Wrapper>
					<ArchiveActionsFollowChatStatus />
				</Wrapper>,
			);

			const tryBlockedAction = async () => {
				const item = await screen.findByRole("menuitem", { name });
				expect(item).toHaveAccessibleDescription(
					"Interrupt or wait for the agent to finish first.",
				);
				fireEvent.click(item);
				await user.keyboard("{Escape}");
			};
			await user.pointer({
				target: screen.getByText("Running agent"),
				keys: "[MouseRight]",
			});
			await tryBlockedAction();
			for (const title of ["Running agent", "Idle parent agent"]) {
				await user.click(
					screen.getByRole("button", { name: `Open actions for ${title}` }),
				);
				await tryBlockedAction();
			}
			expect(update).not.toHaveBeenCalled();
			expect(lookup).not.toHaveBeenCalled();

			await user.click(
				screen.getByRole("button", { name: "Open actions for Idle agent" }),
			);
			fireEvent.click(await screen.findByRole("menuitem", { name }));
			if (name === "Archive agent") {
				await waitFor(() =>
					expect(update).toHaveBeenCalledExactlyOnceWith(
						"idle-archive-actions",
						{ archived: true },
					),
				);
			} else {
				await waitFor(() =>
					expect(lookup).toHaveBeenCalledExactlyOnceWith("workspace-idle"),
				);
			}
		},
	);
});
