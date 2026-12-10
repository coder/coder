import type { Meta, StoryObj } from "@storybook/react-vite";
import { useEffect, useState } from "react";
import { useInfiniteQuery } from "react-query";
import { useLocation } from "react-router";
import {
	expect,
	fireEvent,
	fn,
	screen,
	spyOn,
	userEvent,
	waitFor,
	within,
} from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import {
	chatProjectSummariesKey,
	chatProjectsKey,
} from "#/api/queries/chatProjects";
import {
	chatListKey,
	infiniteChats,
	infiniteProjectFolderChats,
	projectFolderChatsKey,
	toChatListParams,
	userChatProviderConfigsKey,
} from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import type { Chat } from "#/api/typesGenerated";
import { MockChat, MockChatDiffStatus } from "#/testHelpers/chatEntities";
import {
	MockChatProject,
	MockChatProjectSummary,
	MockDefaultOrganization,
	MockOrganization2,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import { useAgentsPageKeybindings } from "../../hooks/useAgentsPageKeybindings";
import {
	type AgentSidebarFilters,
	DEFAULT_AGENT_SIDEBAR_FILTERS as defaultSidebarFilters,
	getSidebarChatListInput,
} from "../../utils/agentSidebarFilters";
import { ChatsSidebar } from "./ChatsSidebar";

// Probe element used by the archived-filter preservation story to surface the
// search string of whatever child route the sidebar's NavLink ends up at.
const ChildSearchProbe = () => {
	const location = useLocation();
	return <div data-testid="child-search">{location.search}</div>;
};

// Probe element used by the settings-link preservation story to surface the
// state.from value passed when navigating to settings.
const SettingsStateProbe = () => {
	const location = useLocation();
	const from = (location.state as { from?: string })?.from ?? "";
	return <div data-testid="settings-state-from">{from}</div>;
};

const defaultModelConfigs: TypesGen.ChatModel[] = [
	{
		id: "config-openai-gpt-4o",
		organization_id: "my-organization-id",
		ai_provider_id: "prov-1",
		model: "gpt-4o",
		display_name: "GPT-4o",
		enabled: true,
		is_default: false,
		context_limit: 200000,
		compression_threshold: 70,
		created_at: "2026-02-18T00:00:00.000Z",
		updated_at: "2026-02-18T00:00:00.000Z",
	},
];

const oneWeekAgo = new Date(Date.now() - 7 * 24 * 60 * 60 * 1000).toISOString();

const buildChat = (overrides: Partial<Chat> = {}): Chat => ({
	...MockChat,
	id: "chat-default",
	last_model_config_id: defaultModelConfigs[0].id,
	created_at: oneWeekAgo,
	updated_at: oneWeekAgo,
	turn_started_at: oneWeekAgo,
	...overrides,
});

const agentsRouting = [
	{ path: "/agents/projects/:projectId", useStoryElement: true },
	{ path: "/agents/:agentId", useStoryElement: true },
	{ path: "/agents", useStoryElement: true },
] satisfies [
	{ path: string; useStoryElement: boolean },
	...{ path: string; useStoryElement: boolean }[],
];

const settingsRouting = [
	{ path: "/ai/settings/coder-agents", useStoryElement: true },
	{ path: "/agents/settings/:section", useStoryElement: true },
	{ path: "/agents/settings", useStoryElement: true },
	...agentsRouting,
] satisfies [
	{ path: string; useStoryElement: boolean },
	...{ path: string; useStoryElement: boolean }[],
];

const meta: Meta<typeof ChatsSidebar> = {
	title: "pages/AgentsPage/ChatsSidebar",
	component: ChatsSidebar,
	decorators: [withAuthProvider, withDashboardProvider],
	beforeEach: () => {
		spyOn(API.experimental, "getChatProjects").mockResolvedValue([]);
		spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue([]);
	},
	args: {
		chatErrorReasons: {},
		modelConfigs: defaultModelConfigs,
		navigateAfterArchive: fn(),
		onRenameTitle: fn(() => Promise.resolve()),
		onBeforeNewAgent: fn(),
		isSearchDialogOpen: false,
		onSearchDialogOpenChange: fn(),
		isCreating: false,
		currentUserId: MockUserOwner.id,
		sidebarFilters: defaultSidebarFilters,
		isPersonalModelOverridesEnabled: true,
		onSidebarFiltersChange: fn(),
	},
	parameters: {
		layout: "fullscreen",
		user: MockUserOwner,
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export default meta;
type Story = StoryObj<typeof ChatsSidebar>;

const ChatsSidebarWithKeybindings = (
	args: React.ComponentProps<typeof ChatsSidebar>,
) => {
	const [isSearchDialogOpen, setIsSearchDialogOpen] = useState(
		args.isSearchDialogOpen,
	);
	const handleSearchDialogOpenChange = (open: boolean) => {
		setIsSearchDialogOpen(open);
		args.onSearchDialogOpenChange(open);
	};

	useAgentsPageKeybindings({
		onNewAgent: args.onBeforeNewAgent ?? (() => {}),
		onToggleSearch: () => handleSearchDialogOpenChange(!isSearchDialogOpen),
	});

	return (
		<ChatsSidebar
			{...args}
			isSearchDialogOpen={isSearchDialogOpen}
			onSearchDialogOpenChange={handleSearchDialogOpenChange}
		/>
	);
};

const ChatsSidebarWithDeferredModels = (
	args: React.ComponentProps<typeof ChatsSidebar>,
) => {
	const [modelsResolved, setModelsResolved] = useState(false);

	useEffect(() => {
		const timeoutID = window.setTimeout(() => setModelsResolved(true), 500);
		return () => window.clearTimeout(timeoutID);
	}, []);

	return (
		<ChatsSidebar
			{...args}
			modelConfigs={modelsResolved ? defaultModelConfigs : []}
			isLoadingModelConfigs={!modelsResolved}
		/>
	);
};

export const ModelNameWaitsForModelsToLoad: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-models-loading",
				title: "Chat loaded before models",
			}),
		],
	},
	render: (args) => <ChatsSidebarWithDeferredModels {...args} />,
	play: async ({ canvasElement }) => {
		// The render harness resolves the model configs after 500ms; wait
		// for the loaded model name.
		await within(canvasElement).findByText("GPT-4o");
	},
};

export const UnavailableHistoricalModel: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-unavailable-model",
				title: "Historical chat",
				last_model_config_id: "foreign-model-config",
			}),
		],
		modelConfigs: [],
	},
};

export const ChatWithTurnSummary: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-turn-summary",
				title: "Update workspace template",
				last_turn_summary: "Added Docker and Terraform validation",
			}),
		],
	},
};

export const ChatActionsTriggerFocusedWithKeyboard: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-keyboard-actions",
				title: "Keyboard focused chat",
			}),
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const trigger = await canvas.findByRole("button", {
			name: "Open actions for Keyboard focused chat",
		});
		trigger.focus();
	},
};

/**
 * While the chat is streaming again the cached last_turn_summary still
 * holds the previous turn's text. The sidebar replaces it with a live
 * "{model} streaming…" label so the status does not look stuck.
 */
export const SharedChat: Story = {
	args: {
		chats: [
			buildChat({
				id: "shared-chat",
				title: "Shared chat",
				owner_id: "sharing-user",
				owner_name: "Sharing User",
				owner_username: "sharing-user",
				shared: true,
				last_turn_summary: "Original chat summary",
			}),
		],
	},
};

export const SharedUnreadChat: Story = {
	args: {
		chats: [
			buildChat({
				id: "shared-unread-chat",
				title: "Shared unread chat",
				owner_id: "sharing-user",
				owner_name: "Sharing User",
				owner_username: "sharing-user",
				shared: true,
				has_unread: true,
				last_turn_summary: "Original unread chat summary",
			}),
		],
	},
};

/** Shared chats expose the copy menu without owner-only actions. */
export const ActiveSharedChatViewerHasCopyMenu: Story = {
	args: {
		chats: [
			buildChat({
				id: "shared-active",
				title: "Shared active chat",
				owner_id: "sharing-user",
				owner_name: "Sharing User",
				owner_username: "sharing-user",
				shared: true,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/shared-active",
				pathParams: { agentId: "shared-active" },
			},
			routing: agentsRouting,
		}),
	},
};

/** Viewers can expand subagents and copy chat details without managing the chat. */
export const SharedChatViewerMenuWithSubagents: Story = {
	args: {
		chats: [
			buildChat({
				id: "shared-parent",
				title: "Shared parent chat",
				owner_id: "sharing-user",
				owner_name: "Sharing User",
				owner_username: "sharing-user",
				shared: true,
				children: [
					buildChat({
						id: "shared-child",
						title: "Shared child chat",
						owner_id: "sharing-user",
						owner_name: "Sharing User",
						owner_username: "sharing-user",
						parent_chat_id: "shared-parent",
						root_chat_id: "shared-parent",
					}),
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/shared-parent",
				pathParams: { agentId: "shared-parent" },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "Open actions for Shared parent chat",
			}),
		);
		await within(document.body).findByRole("menuitem", {
			name: "Show subagents (1)",
		});
	},
};

/**
 * Pin order belongs to the owner, so a chat another user pinned lists under
 * Shared with you instead of joining the viewer's sortable Pinned section.
 */
export const SharedChatPinnedByOwnerStaysInSharedWithYou: Story = {
	args: {
		chats: [
			buildChat({
				id: "own-pinned",
				title: "Own pinned chat",
				pin_order: 1,
			}),
			buildChat({
				id: "shared-pinned-by-owner",
				title: "Shared chat pinned by its owner",
				owner_id: "sharing-user",
				owner_name: "Sharing User",
				owner_username: "sharing-user",
				shared: true,
				pin_order: 1,
			}),
		],
	},
};

export const ChatStreamingOverridesTurnSummary: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-streaming-running",
				title: "Update workspace template",
				status: "running",
				last_turn_summary: "Added Docker and Terraform validation",
			}),
		],
	},
};

/**
 * After streaming ends the server flips status to "waiting" synchronously,
 * but the new last_turn_summary is generated asynchronously and arrives a
 * split second later. The previous turn's text would otherwise flash for
 * that beat. The row remembers the summary observed while streaming and
 * suppresses it on the post-stream render until the new summary lands.
 */
export const StaleTurnSummaryAfterStreamingIsSuppressed: Story = {
	parameters: {
		layout: "fullscreen",
		user: MockUserOwner,
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
		pixel: { exclude: true },
	},
	render: function StaleTurnSummaryAfterStreamingIsSuppressedRender(args) {
		const initialSummary = "Added Docker and Terraform validation";
		const freshSummary = "Validated provider configs and exited cleanly";
		const [phase, setPhase] = useState<
			"streaming" | "stale-after-stream" | "fresh"
		>("streaming");
		useEffect(() => {
			if (phase !== "streaming") {
				return;
			}
			const id = setTimeout(() => setPhase("stale-after-stream"), 50);
			return () => clearTimeout(id);
		}, [phase]);
		const chats = [
			buildChat({
				id: "chat-stale-summary",
				title: "Update workspace template",
				status: phase === "streaming" ? "running" : "waiting",
				last_turn_summary: phase === "fresh" ? freshSummary : initialSummary,
			}),
		];
		return (
			<div data-testid="flicker-harness" data-phase={phase}>
				<button
					data-testid="advance-to-fresh"
					type="button"
					onClick={() => setPhase("fresh")}
				>
					advance
				</button>
				<ChatsSidebar {...args} chats={chats} />
			</div>
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		// Phase 1: chat is streaming, the cached summary is suppressed in
		// favor of the live streaming label.
		await expect(canvas.getByText("GPT-4o streaming…")).toBeInTheDocument();

		// Phase 2: status flips to waiting while the previous summary is
		// still cached server-side. The stale text must not flash; the
		// fallback (model name) shows instead.
		await waitFor(() => {
			expect(canvas.getByTestId("flicker-harness")).toHaveAttribute(
				"data-phase",
				"stale-after-stream",
			);
		});
		await expect(
			canvas.queryByText("GPT-4o streaming…"),
		).not.toBeInTheDocument();
		await expect(
			canvas.queryByText("Added Docker and Terraform validation"),
		).not.toBeInTheDocument();
		await expect(canvas.getByText("GPT-4o")).toBeInTheDocument();

		// Phase 3: the async finalizer updates the summary. The new text
		// is displayed, and the stale-suppression guard is cleared.
		await userEvent.click(canvas.getByTestId("advance-to-fresh"));
		await expect(
			canvas.getByText("Validated provider configs and exited cleanly"),
		).toBeInTheDocument();
	},
};

export const ChatWithTurnSummaryAndError: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-turn-summary-error",
				title: "Fix workspace startup",
				status: "error",
				last_error: {
					message: "Workspace startup failed",
					retryable: false,
				},
				last_turn_summary: "Recreated the workspace image",
			}),
		],
	},
};

export const PausedChat: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-paused",
				title: "Migrate the database",
				status: "paused",
				last_turn_summary: "Generated the migration files",
			}),
		],
	},
};

export const RunningDelegatedChat: Story = {
	args: {
		chats: [
			buildChat({
				id: "root-1",
				title: "Root agent",
				children: [
					buildChat({
						id: "child-running",
						title: "Running child",
						status: "running",
						parent_chat_id: "root-1",
						root_chat_id: "root-1",
					}),
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/child-running",
				pathParams: { agentId: "child-running" },
			},
			routing: agentsRouting,
		}),
	},
};

export const ExpandCollapse: Story = {
	args: {
		chats: [
			buildChat({
				id: "root-2",
				title: "Root for collapse",
				children: [
					buildChat({
						id: "child-collapse",
						title: "Nested child",
						parent_chat_id: "root-2",
						root_chat_id: "root-2",
					}),
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/child-collapse",
				pathParams: { agentId: "child-collapse" },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const toggle = canvas.getByTestId("agents-tree-toggle-root-2");

		toggle.focus();
		await userEvent.keyboard("{Enter}");
	},
};

export const RunningChatPreservesSpinner: Story = {
	args: {
		chats: [
			buildChat({
				id: "root-running",
				title: "Running root agent",
				status: "running",
				children: [
					buildChat({
						id: "child-of-running",
						title: "Child of running",
						parent_chat_id: "root-running",
						root_chat_id: "root-running",
					}),
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/child-of-running",
				pathParams: { agentId: "child-of-running" },
			},
			routing: agentsRouting,
		}),
	},
};

// When a root chat is idle but has a running child, the chevron
// should still be scoped to the icon area hover, not the full row.
export const IdleParentWithRunningChild: Story = {
	args: {
		chats: [
			buildChat({
				id: "idle-parent",
				title: "Idle parent agent",
				status: "waiting",
				children: [
					buildChat({
						id: "running-child",
						title: "Running sub-agent",
						status: "running",
						parent_chat_id: "idle-parent",
						root_chat_id: "idle-parent",
					}),
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/running-child",
				pathParams: { agentId: "running-child" },
			},
			routing: agentsRouting,
		}),
	},
};

export const ActiveChatAncestryExpanded: Story = {
	// This story uses the flat-sibling shape (parent_chat_id on each
	// entry) rather than embedded children. It intentionally
	// exercises the defensive fallback loop in buildChatTree for
	// stale cache data from before root-only pagination landed.
	args: {
		chats: [
			buildChat({ id: "root-active", title: "Active root" }),
			buildChat({
				id: "child-active",
				title: "Active middle",
				parent_chat_id: "root-active",
				root_chat_id: "root-active",
			}),
			buildChat({
				id: "grandchild-active",
				title: "Active leaf",
				parent_chat_id: "child-active",
				root_chat_id: "root-active",
			}),
			buildChat({ id: "other-root", title: "Other root" }),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/grandchild-active",
				pathParams: { agentId: "grandchild-active" },
			},
			routing: agentsRouting,
		}),
	},
};

export const MixedCacheDoesNotDuplicateChild: Story = {
	// Simulates the rollout window where a stale cache entry for a child
	// chat still appears as a flat sibling in the paginated list while
	// the same child is also embedded under its parent. Without the
	// guard in buildChatTree (`if (!parentById.has(chat.id))` around
	// setting the parent link to undefined), the flat entry would
	// overwrite the embedded parent link and the defensive fallback
	// would re-add the child to its parent's children list, producing
	// a React duplicate-key warning and double-render.
	args: {
		chats: [
			buildChat({
				id: "mixed-root",
				title: "Mixed root",
				children: [
					buildChat({
						id: "mixed-child",
						title: "Mixed child",
						parent_chat_id: "mixed-root",
						root_chat_id: "mixed-root",
					}),
				],
			}),
			// Stale flat entry for the same child still present in the
			// cache. It must not cause a duplicate render.
			buildChat({
				id: "mixed-child",
				title: "Mixed child",
				parent_chat_id: "mixed-root",
				root_chat_id: "mixed-root",
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/mixed-child",
				pathParams: { agentId: "mixed-child" },
			},
			routing: agentsRouting,
		}),
	},
};

// Use a fixed offset so the value always falls in the "Today" bucket
// without embedding a literal date that drifts across calendar days.
const recentTimestamp = new Date(Date.now() - 60_000).toISOString();

const timestampAtLocalNoon = (dayOffset: number) => {
	const date = new Date();
	date.setHours(12, 0, 0, 0);
	date.setDate(date.getDate() + dayOffset);
	return date.toISOString();
};
const todayTimestamp = timestampAtLocalNoon(0);
const yesterdayTimestamp = timestampAtLocalNoon(-1);
const thisWeekTimestamp = timestampAtLocalNoon(-3);

const sectionHeaderChats = [
	buildChat({
		id: "pinned-section-one",
		title: "Pinned section one",
		pin_order: 1,
		updated_at: todayTimestamp,
		turn_started_at: todayTimestamp,
	}),
	buildChat({
		id: "pinned-section-two",
		title: "Pinned section two",
		pin_order: 2,
		updated_at: todayTimestamp,
		turn_started_at: todayTimestamp,
	}),
	buildChat({
		id: "today-section-one",
		title: "Today section one",
		updated_at: todayTimestamp,
		turn_started_at: todayTimestamp,
	}),
	buildChat({
		id: "today-section-two",
		title: "Today section two",
		updated_at: todayTimestamp,
		turn_started_at: todayTimestamp,
	}),
	buildChat({
		id: "yesterday-section-one",
		title: "Yesterday section one",
		updated_at: yesterdayTimestamp,
		turn_started_at: yesterdayTimestamp,
	}),
	buildChat({
		id: "week-section-one",
		title: "This week section one",
		updated_at: thisWeekTimestamp,
		turn_started_at: thisWeekTimestamp,
	}),
];

export const SectionHeadersCollapse: Story = {
	args: {
		chats: sectionHeaderChats,
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		// Exercise both section toggles: collapse then re-expand Pinned,
		// then collapse Today and leave it collapsed so the capture shows
		// a collapsed section alongside the expanded ones.
		const pinnedToggle = canvas.getByRole("button", {
			name: "Collapse Pinned section",
		});
		await userEvent.click(pinnedToggle);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Expand Pinned section" }),
		);

		// Collapse Today and leave it collapsed so the capture shows a
		// collapsed section alongside the expanded ones.
		const todayToggle = canvas.getByRole("button", {
			name: "Collapse Today section",
		});
		await userEvent.click(todayToggle);
	},
};

/**
 * Date sections follow when each chat's turn started, while the row time
 * shows its latest update, so a turn started this week and still being
 * updated sits in its turn's section and reads as updated today.
 */
export const SectionsFollowTurnStart: Story = {
	args: {
		chats: [
			buildChat({
				id: "turn-started-today",
				title: "Started today",
				updated_at: todayTimestamp,
				turn_started_at: todayTimestamp,
			}),
			buildChat({
				id: "turn-started-this-week",
				title: "Started this week, updated today",
				updated_at: todayTimestamp,
				turn_started_at: thisWeekTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const MobileHeaderActions: Story = {
	render: ChatsSidebarWithKeybindings,
	args: {
		chats: sectionHeaderChats,
	},
	parameters: {
		// TODO: This story fails when pixel runs its play function. Fix it and remove the exclude.
		pixel: { exclude: true },
		viewport: { defaultViewport: "mobile1" },
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	decorators: [
		(Story) => (
			<div style={{ height: 500, width: 360 }}>
				<Story />
			</div>
		),
	],
};

export const SidebarFilterMenu: Story = {
	args: {
		chats: sectionHeaderChats,
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		await userEvent.click(
			canvas.getByRole("button", { name: "Filter agents" }),
		);
	},
};

export const SectionSwitcherMenu: Story = {
	args: {
		chats: sectionHeaderChats,
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", { name: "Agents" }),
		);
		await within(document.body).findByRole("menuitem", { name: "Agents" });
	},
};

export const SearchDialogKeyboardShortcut: Story = {
	render: ChatsSidebarWithKeybindings,
	args: {
		chats: sectionHeaderChats,
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const searchButton = canvas.getByRole("button", { name: "Search chats" });

		await expect(searchButton).toHaveTextContent("Search");
		await expect(searchButton).toHaveTextContent("Ctrl");
		await expect(searchButton).toHaveTextContent("K");

		await userEvent.click(searchButton);
		const clickedSearchInput = await body.findByRole("combobox", {
			name: "Search chats",
		});
		await waitFor(() => {
			expect(clickedSearchInput).toHaveFocus();
		});
		await userEvent.keyboard("{Escape}");
		await waitFor(() => {
			expect(
				body.queryByRole("combobox", { name: "Search chats" }),
			).not.toBeInTheDocument();
		});

		await userEvent.keyboard("{Control>}k{/Control}");

		const searchInput = await body.findByRole("combobox", {
			name: "Search chats",
		});
		await waitFor(() => {
			expect(searchInput).toHaveFocus();
		});

		await userEvent.type(searchInput, "Fix");
		await expect(searchInput).toHaveValue("Fix");

		await userEvent.keyboard("{Control>}k{/Control}");
		await waitFor(() => {
			expect(
				body.queryByRole("combobox", { name: "Search chats" }),
			).not.toBeInTheDocument();
		});

		await userEvent.keyboard("{Control>}k{/Control}");
		const reopenedSearchInput = await body.findByRole("combobox", {
			name: "Search chats",
		});
		await expect(reopenedSearchInput).toHaveValue("");
	},
};

export const SearchDialogKeyboardShortcutHandlesRenameInput: Story = {
	render: ChatsSidebarWithKeybindings,
	args: {
		chats: [
			buildChat({
				id: "rename-shortcut-target",
				title: "Editable shortcut target",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		// TODO: This story fails when pixel runs its play function. Fix it and remove the exclude.
		pixel: { exclude: true },
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Editable shortcut target",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);

		const input = await body.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		expect(input).toHaveFocus();

		await userEvent.keyboard("{Control>}k{/Control}");

		const searchInput = await body.findByRole("combobox", {
			name: "Search chats",
		});
		await waitFor(() => {
			expect(searchInput).toHaveFocus();
		});
	},
};

export const RenameChatSubmitsNewTitle: Story = {
	args: {
		chats: [
			buildChat({
				id: "rename-target",
				title: "Original title",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Original title",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);

		const input = await body.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		await waitFor(() => {
			expect(input).toHaveValue("Original title");
			expect(input.selectionStart).toBe(0);
			expect(input.selectionEnd).toBe("Original title".length);
		});

		await userEvent.clear(input);
		await userEvent.type(input, "Renamed title", { delay: null });
		await waitFor(() => {
			expect(input).toHaveValue("Renamed title");
		});
		await userEvent.click(body.getByRole("button", { name: "Save" }));

		await waitFor(() => {
			expect(args.onRenameTitle).toHaveBeenCalledWith(
				"rename-target",
				"Renamed title",
			);
		});
		await waitFor(() => {
			expect(
				body.queryByRole("heading", { name: "Rename chat" }),
			).not.toBeInTheDocument();
		});
	},
};

export const CancellingRenameDialogKeepsTitle: Story = {
	args: {
		chats: [
			buildChat({
				id: "rename-cancel",
				title: "Keep me",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Keep me",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);

		const input = await body.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		await userEvent.clear(input);
		await userEvent.type(input, "Discarded edit");
		await userEvent.click(body.getByRole("button", { name: "Cancel" }));

		expect(args.onRenameTitle).not.toHaveBeenCalled();
		expect(canvas.getByText("Keep me")).toBeInTheDocument();
	},
};

const animatedGeneratedTitle =
	"AI suggested title for a complex workspace migration with focused follow up tasks";

export const RenameChatGenerateFillsInput: Story = {
	args: {
		chats: [
			buildChat({
				id: "rename-generate",
				title: "Old title",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onProposeTitle: fn(async () => animatedGeneratedTitle),
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Old title",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);

		const input = await body.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});

		await userEvent.click(body.getByRole("button", { name: "Generate" }));
		await waitFor(
			() => {
				const value = input.value;
				expect(value.length).toBeGreaterThan(0);
				expect(animatedGeneratedTitle.startsWith(value)).toBe(true);
				expect(value).not.toBe(animatedGeneratedTitle);
				expect(body.getByRole("button", { name: "Generate" })).toBeDisabled();
				expect(body.getByRole("button", { name: "Save" })).toBeDisabled();
			},
			{ timeout: 2_000 },
		);
		await waitFor(
			() => {
				expect(input).toHaveValue(animatedGeneratedTitle);
			},
			{ timeout: 4_000 },
		);
		expect(body.getByRole("button", { name: "Generate" })).toBeEnabled();
		expect(body.getByRole("button", { name: "Save" })).toBeEnabled();
		expect(args.onProposeTitle).toHaveBeenCalledWith("rename-generate");
		expect(args.onRenameTitle).not.toHaveBeenCalled();
	},
};

export const RenameChatGenerateErrorSurfacesAlert: Story = {
	args: {
		chats: [
			buildChat({
				id: "rename-generate-error",
				title: "Original title",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onProposeTitle: fn(async () => {
			throw new Error("Proposal provider is temporarily unavailable.");
		}),
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Original title",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);

		await userEvent.click(
			await body.findByRole("button", { name: "Generate" }),
		);

		// Wait for the async proposal failure to surface the error alert.
		await body.findByRole("alert");
	},
};

export const RenameChatGenerateApiErrorWithoutDetailHidesHint: Story = {
	args: {
		chats: [
			buildChat({
				id: "rename-generate-api-error-no-detail",
				title: "Original title",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onProposeTitle: fn(async () => {
			throw mockApiError({
				message: "No default chat model config is configured.",
			});
		}),
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Original title",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);

		await userEvent.click(
			await body.findByRole("button", { name: "Generate" }),
		);

		await body.findByRole("alert");
	},
};

export const RenameChatGenerateApiErrorShowsDetail: Story = {
	args: {
		chats: [
			buildChat({
				id: "rename-generate-api-error",
				title: "Original title",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onProposeTitle: fn(async () => {
			throw mockApiError({
				message: "Failed to generate chat title.",
				detail: "No default chat model config is configured.",
			});
		}),
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Original title",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);

		await userEvent.click(
			await body.findByRole("button", { name: "Generate" }),
		);

		await body.findByRole("alert");
	},
};

export const RenameChatCancelAfterGenerateRestoresTitle: Story = {
	args: {
		chats: [
			buildChat({
				id: "rename-generate-cancel",
				title: "Keep this one",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onProposeTitle: fn(async () => animatedGeneratedTitle),
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ args, canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Keep this one",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);

		const input = await body.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		await userEvent.click(body.getByRole("button", { name: "Generate" }));
		await waitFor(
			() => {
				const value = input.value;
				expect(value.length).toBeGreaterThan(0);
				expect(animatedGeneratedTitle.startsWith(value)).toBe(true);
				expect(value).not.toBe(animatedGeneratedTitle);
				expect(body.getByRole("button", { name: "Generate" })).toBeDisabled();
				expect(body.getByRole("button", { name: "Save" })).toBeDisabled();
			},
			{ timeout: 2_000 },
		);

		await userEvent.click(body.getByRole("button", { name: "Cancel" }));
		await waitFor(() => {
			expect(
				body.queryByRole("heading", { name: "Rename chat" }),
			).not.toBeInTheDocument();
		});
		expect(args.onRenameTitle).not.toHaveBeenCalled();
		expect(canvas.getByText("Keep this one")).toBeInTheDocument();

		await userEvent.click(
			canvas.getByRole("button", {
				name: "Open actions for Keep this one",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);
		const reopenedInput = await body.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		expect(reopenedInput).toHaveValue("Keep this one");
		await new Promise((resolve) => setTimeout(resolve, 300));
		expect(reopenedInput).toHaveValue("Keep this one");
	},
};

export const RenameChatGenerateLateResponseDoesNotClobberOtherChat: Story = {
	args: {
		chats: [
			buildChat({
				id: "rename-generate-a",
				title: "Chat A",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "rename-generate-b",
				title: "Chat B",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		onProposeTitle: fn((chatId: string) => {
			if (chatId === "rename-generate-a") {
				return new Promise<string>((resolve) => {
					setTimeout(() => resolve("Late suggestion for A"), 150);
				});
			}
			return Promise.resolve(`Proposal for ${chatId}`);
		}),
		onRenameTitle: fn(() => Promise.resolve()),
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);

		await userEvent.click(
			canvas.getByRole("button", { name: "Open actions for Chat A" }),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);
		await body.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		await userEvent.click(body.getByRole("button", { name: "Generate" }));

		await userEvent.click(body.getByRole("button", { name: "Cancel" }));

		await userEvent.click(
			await canvas.findByRole("button", {
				name: "Open actions for Chat B",
			}),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Rename chat" }),
		);
		const inputB = await body.findByRole<HTMLInputElement>("textbox", {
			name: "Chat title",
		});
		expect(inputB).toHaveValue("Chat B");
		await userEvent.clear(inputB);
		await userEvent.paste("User edit for B");

		await new Promise((resolve) => setTimeout(resolve, 250));
		expect(inputB).toHaveValue("User edit for B");
		expect(body.queryByRole("alert")).not.toBeInTheDocument();
	},
};

export const RenameChatGenerateLateResponseDoesNotClobberSameChatReopen: Story =
	{
		args: {
			chats: [
				buildChat({
					id: "rename-generate-same",
					title: "Chat same",
					updated_at: recentTimestamp,
					turn_started_at: recentTimestamp,
				}),
			],
			onProposeTitle: fn(() => {
				return new Promise<string>((resolve) => {
					setTimeout(() => resolve("Late suggestion"), 150);
				});
			}),
			onRenameTitle: fn(() => Promise.resolve()),
		},
		parameters: {
			reactRouter: reactRouterParameters({
				location: { path: "/agents" },
				routing: agentsRouting,
			}),
		},
		play: async ({ canvasElement }) => {
			const canvas = within(canvasElement);
			const body = within(document.body);

			await userEvent.click(
				canvas.getByRole("button", { name: "Open actions for Chat same" }),
			);
			await userEvent.click(
				await body.findByRole("menuitem", { name: "Rename chat" }),
			);
			await body.findByRole<HTMLInputElement>("textbox", {
				name: "Chat title",
			});
			await userEvent.click(body.getByRole("button", { name: "Generate" }));

			await userEvent.click(body.getByRole("button", { name: "Cancel" }));

			await userEvent.click(
				await canvas.findByRole("button", {
					name: "Open actions for Chat same",
				}),
			);
			await userEvent.click(
				await body.findByRole("menuitem", { name: "Rename chat" }),
			);
			const input = await body.findByRole<HTMLInputElement>("textbox", {
				name: "Chat title",
			});
			expect(input).toHaveValue("Chat same");
			await userEvent.clear(input);
			await userEvent.paste("User edit");

			await new Promise((resolve) => setTimeout(resolve, 250));
			expect(input).toHaveValue("User edit");
			expect(body.queryByRole("alert")).not.toBeInTheDocument();
		},
	};

export const ArchivedFilterShowsArchivedAgents: Story = {
	args: {
		chats: [
			buildChat({
				id: "archived-1",
				title: "Archived agent one",
				archived: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "archived-2",
				title: "Archived agent two",
				archived: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		sidebarFilters: { ...defaultSidebarFilters, archiveStatus: "archived" },
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const PreservesArchivedFilterOnChatNavigation: Story = {
	args: {
		chats: [
			buildChat({
				id: "archived-nav-1",
				title: "Archived nav target",
				archived: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		sidebarFilters: { ...defaultSidebarFilters, archiveStatus: "archived" },
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents",
				searchParams: { archived: "archived" },
			},
			routing: [
				{ path: "/agents", useStoryElement: true },
				{ path: "/agents/:agentId", element: <ChildSearchProbe /> },
			],
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const link = await canvas.findByRole("link", {
			name: /Archived nav target/,
		});
		await userEvent.click(link);
		await waitFor(() => {
			expect(canvas.getByTestId("child-search")).toHaveTextContent(
				"archived=archived",
			);
		});
	},
};

export const NoArchivedSection: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-a",
				title: "First active agent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "chat-b",
				title: "Second active agent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const ArchivingShowsSpinnerOnly: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "updateChat").mockImplementation(
			() => new Promise(() => {}),
		);
	},
	args: {
		chats: [
			buildChat({
				id: "archiving-chat",
				title: "Chat being archived",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "available-chat",
				title: "Another chat stays available",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: "Open actions for Chat being archived",
			}),
		);
		await userEvent.click(
			await within(document.body).findByRole("menuitem", {
				name: "Archive agent",
			}),
		);
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const DefaultShowsTimestampHidesMenu: Story = {
	args: {
		chats: [
			buildChat({
				id: "default-chat",
				title: "Default state agent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const WithDiffStats: Story = {
	args: {
		chats: [
			buildChat({
				id: "diff-both",
				title: "Agent with additions and deletions",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "diff-both",
						pr_number: 1,
						url: "https://github.com/coder/coder/pull/1",
						additions: 42,
						deletions: 7,
						changed_files: 5,
					},
				],
			}),
			buildChat({
				id: "diff-add-only",
				title: "Agent with additions only",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "diff-add-only",
						pr_number: 2,
						url: "https://github.com/coder/coder/pull/2",
						additions: 120,
						deletions: 0,
						changed_files: 3,
					},
				],
			}),
			buildChat({
				id: "diff-del-only",
				title: "Agent with deletions only",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "diff-del-only",
						pr_number: 3,
						url: "https://github.com/coder/coder/pull/3",
						additions: 0,
						deletions: 35,
						changed_files: 2,
					},
				],
			}),
			buildChat({
				id: "diff-none",
				title: "Agent with no diff changes",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "diff-none",
						pr_number: 4,
						url: "https://github.com/coder/coder/pull/4",
						additions: 0,
						deletions: 0,
						changed_files: 0,
					},
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const WithDiffStatsLight: Story = {
	globals: {
		theme: "light",
	},
	args: {
		chats: [
			buildChat({
				id: "diff-both-light",
				title: "Agent with additions and deletions",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "diff-both-light",
						pr_number: 1,
						url: "https://github.com/coder/coder/pull/1",
						additions: 42,
						deletions: 7,
						changed_files: 5,
					},
				],
			}),
			buildChat({
				id: "diff-add-only-light",
				title: "Agent with additions only",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "diff-add-only-light",
						pr_number: 2,
						url: "https://github.com/coder/coder/pull/2",
						additions: 120,
						deletions: 0,
						changed_files: 3,
					},
				],
			}),
			buildChat({
				id: "diff-del-only-light",
				title: "Agent with deletions only",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "diff-del-only-light",
						pr_number: 3,
						url: "https://github.com/coder/coder/pull/3",
						additions: 0,
						deletions: 35,
						changed_files: 2,
					},
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const WithPRStateIcons: Story = {
	args: {
		chats: [
			buildChat({
				id: "pr-open",
				title: "Open pull request",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "pr-open",
						pr_number: 100,
						url: "https://github.com/coder/coder/pull/100",
						pull_request_title: "feat: add new feature",
						additions: 50,
						deletions: 10,
						changed_files: 4,
					},
				],
			}),
			buildChat({
				id: "pr-draft",
				title: "Draft pull request",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "pr-draft",
						pr_number: 101,
						url: "https://github.com/coder/coder/pull/101",
						pull_request_title: "wip: draft changes",
						pull_request_draft: true,
						additions: 20,
						deletions: 5,
						changed_files: 2,
					},
				],
			}),
			buildChat({
				id: "pr-merged",
				title: "Merged pull request",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "pr-merged",
						pr_number: 102,
						url: "https://github.com/coder/coder/pull/102",
						pull_request_state: "merged",
						pull_request_title: "feat: completed feature",
						additions: 200,
						deletions: 80,
						changed_files: 12,
					},
				],
			}),
			buildChat({
				id: "pr-closed",
				title: "Closed pull request",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "pr-closed",
						pr_number: 103,
						url: "https://github.com/coder/coder/pull/103",
						pull_request_state: "closed",
						pull_request_title: "fix: abandoned approach",
						additions: 15,
						deletions: 3,
						changed_files: 1,
					},
				],
			}),
			buildChat({
				id: "pr-no-state",
				title: "No PR state (branch only)",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "pr-no-state",
						git_branch: "my-branch",
						url: "https://github.com/coder/coder/tree/my-branch",
						pr_number: undefined,
						pull_request_state: undefined,
						pull_request_title: "",
						additions: 10,
						deletions: 2,
						changed_files: 1,
					},
				],
			}),
			// A newer branch-only push becomes the primary, but the
			// sole PR still pairs its icon with its own line stats.
			buildChat({
				id: "pr-with-newer-branch",
				title: "PR with a newer branch push",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "pr-with-newer-branch",
						git_branch: "feat/newer-branch",
						url: "https://github.com/coder/coder/tree/feat/newer-branch",
						pr_number: undefined,
						pull_request_state: undefined,
						pull_request_title: "",
						additions: 0,
						deletions: 0,
						changed_files: 0,
					},
					{
						...MockChatDiffStatus,
						chat_id: "pr-with-newer-branch",
						git_branch: "feat/older-pr",
						pr_number: 104,
						url: "https://github.com/coder/coder/pull/104",
						pull_request_title: "feat: sole PR with newer branch",
						additions: 33,
						deletions: 4,
						changed_files: 2,
					},
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const WithMultiplePRs: Story = {
	args: {
		chats: [
			buildChat({
				id: "multi-pr",
				title: "Agent with three pull requests",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "multi-pr",
						git_branch: "feat/one",
						pr_number: 201,
						url: "https://github.com/coder/coder/pull/201",
						pull_request_title: "feat: add login page",
						additions: 50,
						deletions: 10,
						changed_files: 4,
					},
					{
						...MockChatDiffStatus,
						chat_id: "multi-pr",
						git_branch: "feat/two",
						pr_number: 202,
						url: "https://github.com/coder/coder/pull/202",
						pull_request_title: "fix: correct the login redirect",
						pull_request_draft: true,
						additions: 20,
						deletions: 5,
						changed_files: 2,
					},
					{
						...MockChatDiffStatus,
						chat_id: "multi-pr",
						git_branch: "feat/three",
						pr_number: 203,
						url: "https://github.com/coder/coder/pull/203",
						pull_request_state: "merged",
						pull_request_title: "feat: add the login tests",
						additions: 200,
						deletions: 80,
						changed_files: 12,
					},
				],
			}),
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByLabelText("Open actions for Agent with three pull requests"),
		);
		// The menus portal to the body, outside the story canvas.
		const body = within(document.body);
		await userEvent.click(await body.findByRole("menuitem", { name: "3 PRs" }));
		await body.findByRole("menuitem", { name: /PR #201/ });
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const WithMultiplePRsSelected: Story = {
	args: WithMultiplePRs.args,
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents/multi-pr" },
			routing: agentsRouting,
		}),
	},
};

// Enough PRs to show the submenu's height limit.
export const WithManyPRs: Story = {
	args: {
		chats: [
			buildChat({
				id: "many-prs",
				title: "Agent with fifteen pull requests",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: Array.from({ length: 15 }, (_, index) => ({
					...MockChatDiffStatus,
					chat_id: "many-prs",
					git_branch: `refactor/agents-${index + 1}`,
					url: `https://github.com/coder/coder/pull/${29901 + index}`,
					pr_number: 29901 + index,
					pull_request_title: `refactor(site): split the agents page into smaller parts, step ${index + 1}`,
				})),
			}),
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByLabelText(
				"Open actions for Agent with fifteen pull requests",
			),
		);
		const body = within(document.body);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "15 PRs" }),
		);
		await body.findByRole("menuitem", { name: /PR #29901/ });
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const WithOnePRMenuOpen: Story = {
	args: {
		chats: [
			buildChat({
				id: "one-pr-menu",
				title: "Agent with one pull request",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_statuses: [
					{
						...MockChatDiffStatus,
						chat_id: "one-pr-menu",
						pr_number: 301,
						url: "https://github.com/coder/coder/pull/301",
						pull_request_title:
							"fix(site/src/pages/AgentsPage): keep the session alive when the workspace restarts",
					},
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByLabelText("Open actions for Agent with one pull request"),
		);
		await within(document.body).findByRole("menuitem", { name: /PR #301/ });
	},
};

export const ActiveChatKebabPersistent: Story = {
	args: {
		chats: [
			buildChat({
				id: "active-chat",
				title: "Active chat",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "other-chat",
				title: "Other chat",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/active-chat",
				pathParams: { agentId: "active-chat" },
			},
			routing: agentsRouting,
		}),
	},
};

export const ActiveChatContextMenuOpen: Story = {
	args: {
		chats: [
			buildChat({
				id: "active-context-menu",
				title: "Active context menu chat",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/active-context-menu",
				pathParams: { agentId: "active-context-menu" },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		fireEvent.contextMenu(
			within(canvasElement).getByTestId("agents-tree-node-active-context-menu"),
		);
		await within(document.body).findByText("Pin agent");
	},
};

export const WithUnreadChats: Story = {
	args: {
		chats: [
			buildChat({
				id: "unread-1",
				title: "Unread chat with new activity",
				has_unread: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "read-1",
				title: "Already read chat",
				has_unread: false,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "unread-2",
				title: "Another unread chat",
				has_unread: true,
				status: "running",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "unread-active",
				title: "Unread but currently viewed",
				has_unread: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/unread-active",
				pathParams: { agentId: "unread-active" },
			},
			routing: agentsRouting,
		}),
	},
};

export const ArchivedAgentUnarchiveOption: Story = {
	args: {
		chats: [
			buildChat({
				id: "archived-unarchive",
				title: "Archived agent with unarchive",
				archived: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		sidebarFilters: { ...defaultSidebarFilters, archiveStatus: "archived" },
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const trigger = await canvas.findByLabelText(
			"Open actions for Archived agent with unarchive",
		);
		await userEvent.click(trigger);
		await within(document.body).findByText("Unarchive agent");
	},
};

export const AgentWithWorkspaceMenuFull: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-with-workspace",
				title: "Agent with workspace",
				workspace_id: "workspace-1",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const trigger = await canvas.findByLabelText(
			"Open actions for Agent with workspace",
		);
		await userEvent.click(trigger);
		await within(document.body).findByText("Pin agent");
	},
};

export const AgentWithWorkspaceContextMenuFull: Story = {
	args: {
		chats: [
			buildChat({
				id: "chat-with-context-menu",
				title: "Agent with context menu",
				workspace_id: "workspace-1",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		fireEvent.contextMenu(
			within(canvasElement).getByTestId(
				"agents-tree-node-chat-with-context-menu",
			),
		);
		await within(document.body).findByText("Pin agent");
	},
};

export const ArchiveActionsFollowChatStatus: Story = {
	args: {
		chats: [
			buildChat({
				id: "running-archive-actions",
				title: "Running agent",
				status: "running",
				workspace_id: "workspace-running",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "idle-archive-actions",
				title: "Idle agent",
				status: "waiting",
				workspace_id: "workspace-idle",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "idle-parent-archive-actions",
				title: "Idle parent agent",
				status: "waiting",
				workspace_id: "workspace-idle-parent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				children: [
					buildChat({
						id: "running-child-archive-actions",
						title: "Running sub-agent",
						status: "running",
						parent_chat_id: "idle-parent-archive-actions",
						root_chat_id: "idle-parent-archive-actions",
					}),
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await waitFor(() => {
			expect(canvas.getByText("Running agent")).toBeInTheDocument();
			expect(canvas.getByText("Idle agent")).toBeInTheDocument();
		});

		await userEvent.click(
			canvas.getByLabelText("Open actions for Running agent"),
		);
		let body = within(document.body);
		expect(
			await body.findByRole("menuitem", { name: "Archive agent" }),
		).toHaveAttribute("aria-disabled", "true");
		expect(
			body.getByRole("menuitem", { name: "Archive & delete workspace" }),
		).toHaveAttribute("aria-disabled", "true");
		await userEvent.keyboard("{Escape}");
		await waitFor(() => {
			expect(within(document.body).queryByRole("menu")).not.toBeInTheDocument();
		});

		fireEvent.contextMenu(
			canvas.getByTestId("agents-tree-node-running-archive-actions"),
		);
		body = within(document.body);
		expect(
			await body.findByRole("menuitem", { name: "Archive agent" }),
		).toHaveAttribute("aria-disabled", "true");
		expect(
			body.getByRole("menuitem", { name: "Archive & delete workspace" }),
		).toHaveAttribute("aria-disabled", "true");
		await userEvent.keyboard("{Escape}");
		await waitFor(() => {
			expect(within(document.body).queryByRole("menu")).not.toBeInTheDocument();
		});

		await userEvent.click(canvas.getByLabelText("Open actions for Idle agent"));
		body = within(document.body);
		expect(
			await body.findByRole("menuitem", { name: "Archive agent" }),
		).not.toHaveAttribute("aria-disabled", "true");
		expect(
			body.getByRole("menuitem", { name: "Archive & delete workspace" }),
		).not.toHaveAttribute("aria-disabled", "true");
		await userEvent.keyboard("{Escape}");
		await waitFor(() => {
			expect(within(document.body).queryByRole("menu")).not.toBeInTheDocument();
		});

		// Archive cascades over the family, so an idle parent with a
		// running child must stay blocked, with the reason exposed.
		await userEvent.click(
			canvas.getByLabelText("Open actions for Idle parent agent"),
		);
		body = within(document.body);
		const parentArchiveItem = await body.findByRole("menuitem", {
			name: "Archive agent",
		});
		expect(parentArchiveItem).toHaveAttribute("aria-disabled", "true");
		expect(
			body.getByRole("menuitem", { name: "Archive & delete workspace" }),
		).toHaveAttribute("aria-disabled", "true");
		const hint = "Interrupt or wait for the agent to finish first.";
		// The menu content fades in, so visibility needs a retry window.
		await waitFor(() => {
			expect(body.getByText(hint)).toBeVisible();
		});
		expect(parentArchiveItem).toHaveAccessibleDescription(hint);
	},
};

// A collapsed parent chat exposes a "Show subagents (N)" action in its
// actions menu; selecting it expands the children and the label flips to
// "Hide subagents". Leaf chats never show the toggle.
export const SubagentsMenuToggle: Story = {
	args: {
		chats: [
			buildChat({
				id: "root-subagents",
				title: "Parent with subagents",
				workspace_id: "workspace-1",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				children: [
					buildChat({
						id: "subagent-1",
						title: "Subagent one",
						parent_chat_id: "root-subagents",
						root_chat_id: "root-subagents",
					}),
					buildChat({
						id: "subagent-2",
						title: "Subagent two",
						parent_chat_id: "root-subagents",
						root_chat_id: "root-subagents",
					}),
					buildChat({
						id: "subagent-3",
						title: "Subagent three",
						parent_chat_id: "root-subagents",
						root_chat_id: "root-subagents",
					}),
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			// Route to the parent (not a child) so the tree starts collapsed and
			// the menu reads "Show subagents (3)".
			location: {
				path: "/agents/root-subagents",
				pathParams: { agentId: "root-subagents" },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByText("Parent with subagents");

		const trigger = canvas.getByLabelText(
			"Open actions for Parent with subagents",
		);
		await userEvent.click(trigger);
		const body = within(document.body);
		const showSubagents = await body.findByText("Show subagents (3)");

		// Selecting the toggle closes the menu and expands the children.
		await userEvent.click(showSubagents);
		await canvas.findByText("Subagent one");

		// Reopen the menu so the final state shows the expanded children and
		// the inverse "Hide subagents" action.
		await userEvent.click(
			canvas.getByLabelText("Open actions for Parent with subagents"),
		);
		await within(document.body).findByText("Hide subagents");
	},
};

export const ArchivedChildChatRowHasCopyMenu: Story = {
	args: {
		chats: [
			buildChat({
				id: "root-archived",
				title: "Archived root agent",
				archived: true,
				children: [
					buildChat({
						id: "child-archived",
						title: "Archived child agent",
						archived: true,
						parent_chat_id: "root-archived",
						root_chat_id: "root-archived",
					}),
				],
			}),
		],
		sidebarFilters: { ...defaultSidebarFilters, archiveStatus: "archived" },
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/child-archived",
				pathParams: { agentId: "child-archived" },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		fireEvent.contextMenu(
			canvas.getByTestId("agents-tree-node-child-archived"),
		);
		await within(document.body).findByRole("menuitem", { name: "Copy ID" });
	},
};

export const ChildChatMenuHidesArchiveActions: Story = {
	args: {
		chats: [
			buildChat({
				id: "root-child-menu",
				title: "Root agent",
				children: [
					buildChat({
						id: "child-menu",
						title: "Child agent",
						parent_chat_id: "root-child-menu",
						root_chat_id: "root-child-menu",
						workspace_id: "workspace-1",
					}),
				],
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/child-menu",
				pathParams: { agentId: "child-menu" },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const trigger = await canvas.findByLabelText(
			"Open actions for Child agent",
		);
		await userEvent.click(trigger);
		await within(document.body).findByText("Rename chat");
	},
};

export const PinnedChatsSection: Story = {
	args: {
		chats: [
			buildChat({
				id: "pinned-1",
				title: "My pinned agent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				pin_order: 1,
			}),
			buildChat({
				id: "unpinned-1",
				title: "Regular agent one",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
			buildChat({
				id: "unpinned-2",
				title: "Regular agent two",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const PinUnpinContextMenu: Story = {
	args: {
		chats: [
			buildChat({
				id: "pin-test",
				title: "Agent to pin",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Agent to pin"),
		);
	},
};

export const UnpinContextMenu: Story = {
	args: {
		chats: [
			buildChat({
				id: "unpin-test",
				title: "Agent to unpin",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				pin_order: 1,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Agent to unpin"),
		);
	},
};

// The middle pin's menu shows both "Move up" and "Move down".
export const ReorderPinMenu: Story = {
	args: {
		chats: [
			buildChat({
				id: "pin-1",
				title: "First pin",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				pin_order: 1,
			}),
			buildChat({
				id: "pin-2",
				title: "Middle pin",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				pin_order: 2,
			}),
			buildChat({
				id: "pin-3",
				title: "Last pin",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				pin_order: 3,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Middle pin"),
		);
	},
};

export const ReadStateContextMenu: Story = {
	args: {
		chats: [
			buildChat({
				id: "unread-agent",
				title: "Unread agent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				has_unread: true,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Unread agent"),
		);
		await within(document.body).findByText("Mark as read");
	},
};

export const ReadStateUpdatePending: Story = {
	...ReadStateContextMenu,
	beforeEach: () => {
		spyOn(API.experimental, "updateChat").mockImplementation(
			() => new Promise(() => {}),
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Unread agent"),
		);
		await userEvent.click(
			await within(document.body).findByRole("menuitem", {
				name: "Mark as read",
			}),
		);
		await waitFor(() => {
			if (getComputedStyle(document.body).pointerEvents === "none") {
				throw new Error("Waiting for the actions menu to finish closing.");
			}
		});
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Unread agent"),
		);
		await within(document.body).findByRole("menuitem", {
			name: "Mark as read",
		});
	},
};

/**
 * The read toggle is hidden for the chat the user already has open,
 * because opening a chat marks it read and would undo the toggle.
 */
export const ActiveChatContextMenuHasNoReadToggle: Story = {
	args: {
		chats: [
			buildChat({
				id: "active-unread-agent",
				title: "Active unread agent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				has_unread: true,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/active-unread-agent",
				pathParams: { agentId: "active-unread-agent" },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Active unread agent"),
		);
		await within(document.body).findByText("Rename chat");
	},
};

export const CopySubmenuDropdownMenu: Story = {
	args: {
		chats: [
			buildChat({
				id: "copy-agent",
				title: "Copy agent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_status: {
					chat_id: "copy-agent",
					pull_request_title: "",
					pull_request_draft: false,
					changes_requested: false,
					additions: 0,
					deletions: 0,
					changed_files: 0,
					head_branch: "jakehwll/copy-branch",
				},
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Copy agent"),
		);
		await userEvent.click(
			await within(document.body).findByRole("menuitem", { name: "Copy" }),
		);
		await within(document.body).findByRole("menuitem", { name: "Copy branch" });
	},
};

export const CopySubmenuContextMenu: Story = {
	...CopySubmenuDropdownMenu,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.pointer({
			keys: "[MouseRight]",
			target: canvas.getByText("Copy agent"),
		});
		await userEvent.click(
			await screen.findByRole("menuitem", { name: "Copy" }),
		);
	},
};

export const CopyIDWithoutBranch: Story = {
	args: {
		chats: [
			buildChat({
				id: "no-branch-agent",
				title: "No branch agent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				diff_status: undefined,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for No branch agent"),
		);
		await within(document.body).findByRole("menuitem", { name: "Copy ID" });
	},
};

/** Copying is read-only, so it stays available on another user's shared chat. */
export const CopyIDOnSharedChat: Story = {
	args: {
		chats: [
			buildChat({
				id: "shared-copy-agent",
				title: "Shared copy agent",
				owner_id: "sharing-user",
				owner_name: "Sharing User",
				owner_username: "sharing-user",
				shared: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Shared copy agent"),
		);
		await within(document.body).findByRole("menuitem", { name: "Copy ID" });
	},
};

/**
 * Archived child chats have no archive or unarchive actions, so Copy ID
 * is the whole menu when no branch is available.
 */
export const CopyIDOnArchivedChildChat: Story = {
	args: {
		chats: [
			buildChat({
				id: "archived-copy-parent",
				title: "Archived copy parent",
				archived: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
				children: [
					buildChat({
						id: "archived-copy-child",
						title: "Archived copy child",
						archived: true,
						parent_chat_id: "archived-copy-parent",
						root_chat_id: "archived-copy-parent",
						updated_at: recentTimestamp,
						turn_started_at: recentTimestamp,
					}),
				],
			}),
			buildChat({
				id: "archived-copy-child",
				title: "Archived copy child",
				archived: true,
				parent_chat_id: "archived-copy-parent",
				root_chat_id: "archived-copy-parent",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		sidebarFilters: { ...defaultSidebarFilters, archiveStatus: "archived" },
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Archived copy parent"),
		);
		await userEvent.click(
			await body.findByRole("menuitem", { name: "Show subagents (1)" }),
		);
		await userEvent.click(
			await canvas.findByLabelText("Open actions for Archived copy child"),
		);
		await body.findByRole("menuitem", { name: "Copy ID" });
	},
};

export const FilterOnTimeGroupNoPins: Story = {
	args: {
		chats: [
			buildChat({
				id: "today-only",
				title: "Today Chat",
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: agentsRouting,
		}),
	},
};

export const SettingsAPIKeysAdmin: Story = {
	args: {
		chats: [],
		isAdmin: true,
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents/settings/api-keys" },
			routing: settingsRouting,
		}),
	},
};

export const SettingsUserAgentsNonAdmin: Story = {
	args: {
		chats: [],
		isAdmin: false,
	},
	parameters: {
		queries: [
			{
				key: userChatProviderConfigsKey,
				data: [],
			},
		],
		reactRouter: reactRouterParameters({
			location: { path: "/agents/settings/user-agents" },
			routing: settingsRouting,
		}),
	},
};

export const SettingsUserAgentsFeatureDisabled: Story = {
	args: {
		chats: [],
		isAdmin: false,
		isPersonalModelOverridesEnabled: false,
	},
	parameters: {
		queries: [
			{
				key: userChatProviderConfigsKey,
				data: [],
			},
		],
		reactRouter: reactRouterParameters({
			location: { path: "/agents/settings/general" },
			routing: settingsRouting,
		}),
	},
};

export const SettingsUserAgentsAdmin: Story = {
	args: {
		chats: [],
		isAdmin: true,
		canManageAgentSettings: true,
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: { path: "/agents/settings/user-agents" },
			routing: settingsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const agentsLink = canvas.getByRole("link", { name: "Agents" });
		await expect(agentsLink).toHaveAttribute("aria-current", "page");
		const manageAgentsLink = canvas.getByRole("link", {
			name: "Manage agents",
		});
		expect(manageAgentsLink).toHaveAttribute(
			"href",
			"/ai/settings/coder-agents",
		);
	},
};

export const SettingsManageAgentsOrgModelAdmin: Story = {
	args: {
		chats: [],
		isAdmin: false,
		canManageAgentSettings: true,
	},
	parameters: {
		queries: [
			{
				key: userChatProviderConfigsKey,
				data: [],
			},
		],
		reactRouter: reactRouterParameters({
			location: { path: "/agents/settings/general" },
			routing: settingsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const manageAgentsLink = await canvas.findByRole("link", {
			name: "Manage agents",
		});
		expect(manageAgentsLink).toHaveAttribute(
			"href",
			"/ai/settings/coder-agents",
		);
		// API-key visibility stays tied to isAdmin and configured providers.
		expect(
			canvas.queryByRole("link", { name: "Secrets (API keys)" }),
		).not.toBeInTheDocument();
	},
};

export const PreservesArchivedFilterOnSettingsNavigation: Story = {
	args: {
		chats: [
			buildChat({
				id: "archived-settings-1",
				title: "Archived settings target",
				archived: true,
				updated_at: recentTimestamp,
				turn_started_at: recentTimestamp,
			}),
		],
		sidebarFilters: { ...defaultSidebarFilters, archiveStatus: "archived" },
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents",
				searchParams: { archived: "archived" },
			},
			routing: [
				{
					path: "/agents/settings",
					element: <SettingsStateProbe />,
				},
				...agentsRouting,
			],
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const settingsLink = await canvas.findByRole("link", { name: "Settings" });
		await userEvent.click(settingsLink);
		await waitFor(() => {
			const fromValue =
				canvas.getByTestId("settings-state-from").textContent ?? "";
			expect(fromValue).toContain("/agents");
			expect(fromValue).toContain("archived=archived");
		});
	},
};

const mockLooseChat = buildChat({
	id: "loose-chat",
	title: "Loose chat",
	organization_id: MockChatProject.organization_id,
});

const mockProjectChats = [
	mockLooseChat,
	buildChat({
		id: "project-chat",
		title: "Project chat",
		organization_id: MockChatProject.organization_id,
		project_id: MockChatProject.id,
	}),
];

const launchFolderChatsKey = projectFolderChatsKey(
	MockChatProject.id,
	toChatListParams(getSidebarChatListInput(defaultSidebarFilters)),
);

export const ProjectFolderCollapsed: Story = {
	args: { chats: mockProjectChats },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
};

export const PinnedChatsAndProjects: Story = {
	args: {
		chats: [
			buildChat({
				id: "pinned-project-chat",
				title: "Pinned chat in a project",
				project_id: MockChatProject.id,
				pin_order: 1,
			}),
			buildChat({ id: "pinned-chat", title: "Pinned chat", pin_order: 2 }),
			mockLooseChat,
		],
	},
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
};

export const PinnedChatProjectTooltip: Story = {
	args: PinnedChatsAndProjects.args,
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
	play: async ({ canvasElement }) => {
		const link = await within(canvasElement).findByRole("link", {
			name: /Pinned chat in a project/,
		});
		link.focus();
		await screen.findByRole("tooltip");
	},
};

export const ProjectFolderWithUnreadChats: Story = {
	args: { chats: mockProjectChats },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{
				key: chatProjectSummariesKey,
				data: [{ ...MockChatProjectSummary, own_unread_count: 3 }],
			},
		],
	},
};

// The summary counts only active chats, so the archived view hides the badge.
export const ArchivedProjectFolderWithUnreadChats: Story = {
	args: {
		chats: [],
		sidebarFilters: { ...defaultSidebarFilters, archiveStatus: "archived" },
	},
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{
				key: chatProjectSummariesKey,
				data: [{ ...MockChatProjectSummary, own_unread_count: 3 }],
			},
		],
	},
};

// The folder lists only matching chats, so the summary count is hidden.
export const FilteredProjectFolderWithUnreadChats: Story = {
	args: {
		chats: [],
		sidebarFilters: { ...defaultSidebarFilters, chatStatuses: ["running"] },
	},
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{
				key: chatProjectSummariesKey,
				data: [{ ...MockChatProjectSummary, own_unread_count: 3 }],
			},
		],
	},
};

const startKeyboardDrag = async (canvasElement: HTMLElement, title: RegExp) => {
	const row = await within(canvasElement).findByRole("link", {
		name: title,
		description: /pick up a chat/i,
	});
	row.focus();
	await userEvent.keyboard("[Space]");
};

export const ChatDraggedOverProjectFolder: Story = {
	args: { chats: [mockLooseChat] },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
	play: async ({ canvasElement }) => {
		await startKeyboardDrag(canvasElement, /Loose chat/);
		await userEvent.keyboard("[ArrowUp]");
	},
};

/** Reads the cached chat list so the drop moves the chat. */
export const ChatDroppedOnProjectFolder: Story = {
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
			{ key: launchFolderChatsKey, data: { pages: [[]], pageParams: [0] } },
			{
				key: chatListKey(
					toChatListParams({ sources: defaultSidebarFilters.sources }),
				),
				data: { pages: [mockProjectChats], pageParams: [0] },
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "updateChat").mockResolvedValue(undefined);
		// The move refetches the opened folder's chats.
		spyOn(API.experimental, "getChats").mockResolvedValue([]);
	},
	render: function ChatDroppedOnProjectFolderRender(args) {
		// Stories have no API server, so the list must not fetch.
		const chatsQuery = useInfiniteQuery({
			...infiniteChats({ sources: defaultSidebarFilters.sources }),
			enabled: false,
		});
		return (
			<ChatsSidebar {...args} chats={chatsQuery.data?.pages.flat() ?? []} />
		);
	},
	play: async ({ canvasElement }) => {
		await startKeyboardDrag(canvasElement, /Loose chat/);
		await userEvent.keyboard("[ArrowUp]");
		// Space drops on the folder only after the sensor has moved over it.
		await screen.findByText("Chat Loose chat is over project Launch.");
		await userEvent.keyboard("[Space]");
	},
};

const mockBillingProject: TypesGen.ChatProject = {
	...MockChatProject,
	id: "billing-project",
	name: "Billing",
};

const mockOtherOrganizationProject: TypesGen.ChatProject = {
	...MockChatProject,
	id: "other-organization-project",
	name: "Research",
	organization_id: MockOrganization2.id,
};

const mockBillingProjectSummary: TypesGen.ChatProjectSummary = {
	...MockChatProjectSummary,
	project_id: mockBillingProject.id,
	pin_order: 2,
};

const mockOtherOrganizationProjectSummary: TypesGen.ChatProjectSummary = {
	...MockChatProjectSummary,
	project_id: mockOtherOrganizationProject.id,
	pin_order: 3,
};

export const PinnedProjectDragged: Story = {
	args: { chats: [mockLooseChat] },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject, mockBillingProject] },
			{
				key: chatProjectSummariesKey,
				data: [MockChatProjectSummary, mockBillingProjectSummary],
			},
		],
	},
	play: async ({ canvasElement }) => {
		await startKeyboardDrag(canvasElement, /^Launch$/);
		await userEvent.keyboard("[ArrowDown]");
	},
};

export const PinnedProjectMoveMenu: Story = {
	args: { chats: [mockLooseChat] },
	parameters: {
		queries: [
			{
				key: chatProjectsKey,
				data: [
					MockChatProject,
					mockBillingProject,
					mockOtherOrganizationProject,
				],
			},
			{
				key: chatProjectSummariesKey,
				data: [
					MockChatProjectSummary,
					mockBillingProjectSummary,
					mockOtherOrganizationProjectSummary,
				],
			},
		],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", {
				name: "Open project actions for Billing",
			}),
		);
	},
};

export const LooseChatDragMutesUnavailableTargets: Story = {
	args: { chats: [mockLooseChat] },
	parameters: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		queries: [
			{
				key: chatProjectsKey,
				data: [
					MockChatProject,
					mockBillingProject,
					mockOtherOrganizationProject,
				],
			},
			{
				key: chatProjectSummariesKey,
				data: [
					MockChatProjectSummary,
					mockBillingProjectSummary,
					mockOtherOrganizationProjectSummary,
				],
			},
		],
	},
	play: async ({ canvasElement }) => {
		await startKeyboardDrag(canvasElement, /Loose chat/);
	},
};

export const ProjectChatDragMutesItsFolder: Story = {
	args: {
		chats: [
			buildChat({
				id: "launch-chat",
				title: "Launch chat",
				organization_id: MockChatProject.organization_id,
				project_id: MockChatProject.id,
			}),
		],
	},
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject, mockBillingProject] },
			{
				key: chatProjectSummariesKey,
				data: [MockChatProjectSummary, mockBillingProjectSummary],
			},
			{ key: launchFolderChatsKey, data: { pages: [[]], pageParams: [0] } },
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		await startKeyboardDrag(canvasElement, /Launch chat/);
	},
};

export const ProjectFolderExpanded: Story = {
	args: { chats: mockProjectChats },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
			{ key: launchFolderChatsKey, data: { pages: [[]], pageParams: [0] } },
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
};

const mockPinnedProjectChat = buildChat({
	id: "pinned-project-chat",
	title: "Pinned project chat",
	organization_id: MockChatProject.organization_id,
	project_id: MockChatProject.id,
	pin_order: 1,
});

const mockSecondPinnedProjectChat = buildChat({
	id: "second-pinned-project-chat",
	title: "Second pinned project chat",
	organization_id: MockChatProject.organization_id,
	project_id: MockChatProject.id,
	pin_order: 2,
});

/** The pinned project chat is listed in Pinned and only counted in its folder. */
export const ProjectFolderWithPinnedChat: Story = {
	args: { chats: [...mockProjectChats, mockPinnedProjectChat] },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
			{ key: launchFolderChatsKey, data: { pages: [[]], pageParams: [0] } },
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
};

const ownAndSharedSidebarFilters = {
	...defaultSidebarFilters,
	sources: ["created_by_me", "shared_with_me"],
} satisfies AgentSidebarFilters;
const mockUnpinnedProject = {
	...MockChatProject,
	id: "unpinned-project",
	name: "Unpinned project",
};

const mockSharedPinnedProjectChat = buildChat({
	id: "shared-pinned-project-chat",
	title: "Shared chat in a pinned project",
	owner_id: "sharing-user",
	owner_name: "Sharing User",
	owner_username: "sharing-user",
	shared: true,
	organization_id: MockChatProject.organization_id,
	project_id: MockChatProject.id,
	pin_order: 1,
});

/**
 * A shared chat in a pinned project lists in its folder, even when its owner
 * pinned it; a shared chat in an unpinned project lists under Shared with you.
 */
export const SharedChatsInProjects: Story = {
	args: {
		sidebarFilters: ownAndSharedSidebarFilters,
		chats: [
			mockLooseChat,
			mockSharedPinnedProjectChat,
			buildChat({
				...mockSharedPinnedProjectChat,
				id: "shared-unpinned-project-chat",
				title: "Shared chat in an unpinned project",
				organization_id: mockUnpinnedProject.organization_id,
				project_id: mockUnpinnedProject.id,
				pin_order: 0,
			}),
		],
	},
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject, mockUnpinnedProject] },
			{
				key: chatProjectSummariesKey,
				data: [
					MockChatProjectSummary,
					{
						...MockChatProjectSummary,
						project_id: mockUnpinnedProject.id,
						pinned: false,
						pin_order: 0,
					},
				],
			},
			{
				key: projectFolderChatsKey(
					MockChatProject.id,
					toChatListParams(getSidebarChatListInput(ownAndSharedSidebarFilters)),
				),
				data: { pages: [[]], pageParams: [0] },
			},
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
};

/** A folder whose chats are all pinned shows their count, not its empty state. */
export const ProjectFolderWithOnlyPinnedChats: Story = {
	args: {
		chats: [mockLooseChat, mockPinnedProjectChat, mockSecondPinnedProjectChat],
	},
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
			{ key: launchFolderChatsKey, data: { pages: [[]], pageParams: [0] } },
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
};

const mockOlderProjectChat = buildChat({
	id: "older-project-chat",
	title: "Older project chat",
	organization_id: MockChatProject.organization_id,
	project_id: MockChatProject.id,
});

export const ProjectFolderWithUnloadedChat: Story = {
	args: { chats: [mockLooseChat] },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
			{
				key: launchFolderChatsKey,
				data: { pages: [[mockOlderProjectChat]], pageParams: [0] },
			},
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
};

// More pins than the sidebar's first page holds leave this one unloaded.
const mockUnloadedPinnedProjectChat = buildChat({
	id: "unloaded-pinned-project-chat",
	title: "Unloaded pinned project chat",
	organization_id: MockChatProject.organization_id,
	project_id: MockChatProject.id,
	pin_order: 51,
});

export const ProjectFolderWithUnloadedPinnedChat: Story = {
	args: { chats: [mockLooseChat] },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
			{
				key: launchFolderChatsKey,
				data: {
					pages: [[mockUnloadedPinnedProjectChat, mockOlderProjectChat]],
					pageParams: [0],
				},
			},
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
};

// A full page (the query's limit is 50) means the folder has another page.
const mockFullPageOfProjectChats = Array.from({ length: 50 }, (_, index) =>
	buildChat({
		id: `paged-project-chat-${index + 1}`,
		title: `Project chat ${index + 1}`,
		organization_id: MockChatProject.organization_id,
		project_id: MockChatProject.id,
	}),
);

export const ProjectFolderChatsLoadingNextPage: Story = {
	args: { chats: [mockLooseChat] },
	// The sidebar fills its parent, so it needs a height for the folder's
	// end to scroll into view.
	decorators: [
		(Story) => (
			<div className="h-125 w-90">
				<Story />
			</div>
		),
	],
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
			{
				key: launchFolderChatsKey,
				data: { pages: [mockFullPageOfProjectChats], pageParams: [0] },
			},
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
	beforeEach: () => {
		spyOn(API.experimental, "getChats").mockReturnValue(new Promise(() => {}));
	},
	render: function ProjectFolderChatsLoadingNextPageRender(args) {
		const { fetchNextPage } = useInfiniteQuery({
			...infiniteProjectFolderChats(
				MockChatProject.id,
				getSidebarChatListInput(defaultSidebarFilters),
			),
			enabled: false,
		});
		// Pixel's browser does not report the sentinel's intersection, so
		// start the next page here instead of by scrolling.
		useEffect(() => {
			void fetchNextPage();
		}, [fetchNextPage]);
		return <ChatsSidebar {...args} />;
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const spinner = await canvas.findByTitle("Loading spinner");
		spinner.scrollIntoView({ block: "end" });
	},
};

export const ProjectFolderChatsLoading: Story = {
	args: { chats: [mockLooseChat] },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
	beforeEach: () => {
		spyOn(API.experimental, "getChats").mockReturnValue(new Promise(() => {}));
	},
};

export const ProjectFolderChatsLoadError: Story = {
	args: { chats: mockProjectChats },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${MockChatProject.id}`,
				pathParams: { projectId: MockChatProject.id },
			},
			routing: agentsRouting,
		}),
	},
	beforeEach: () => {
		spyOn(API.experimental, "getChats").mockRejectedValue(
			mockApiError({ message: "Failed to load chats." }),
		);
	},
	play: async () => {
		// The folder query retries before it reports the error.
		await screen.findByRole(
			"button",
			{ name: `Retry loading chats in ${MockChatProject.name}` },
			{ timeout: 10_000 },
		);
	},
};

const mockOtherOrganizationLaunchProject: TypesGen.ChatProject = {
	...MockChatProject,
	id: "other-organization-launch-project",
	organization_id: MockOrganization2.id,
};

const mockOtherOrganizationLaunchProjectSummary: TypesGen.ChatProjectSummary = {
	...MockChatProjectSummary,
	project_id: mockOtherOrganizationLaunchProject.id,
	pin_order: 2,
};

export const SameNamedProjects: Story = {
	args: { chats: mockProjectChats },
	parameters: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		queries: [
			{
				key: chatProjectsKey,
				data: [MockChatProject, mockOtherOrganizationLaunchProject],
			},
			{
				key: chatProjectSummariesKey,
				data: [
					MockChatProjectSummary,
					mockOtherOrganizationLaunchProjectSummary,
				],
			},
		],
	},
};

export const ProjectActionsWithoutUpdateOrDeletePermission: Story = {
	args: { chats: mockProjectChats },
	parameters: {
		queries: [
			{
				key: chatProjectsKey,
				data: [
					{
						...MockChatProject,
						permissions: { update: false, delete: false, share: false },
					},
				],
			},
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", {
				name: `Open project actions for ${MockChatProject.name}`,
			}),
		);
	},
};

export const ProjectActionsWithoutDeletePermission: Story = {
	args: { chats: mockProjectChats },
	parameters: {
		queries: [
			{
				key: chatProjectsKey,
				data: [
					{
						...MockChatProject,
						permissions: { update: true, delete: false, share: true },
					},
				],
			},
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", {
				name: `Open project actions for ${MockChatProject.name}`,
			}),
		);
	},
};

export const ProjectChatWithoutLoadedProject: Story = {
	args: {
		chats: [
			buildChat({
				id: "unloaded-project-chat",
				title: "Chat in an unloaded project",
				project_id: "unloaded-project",
			}),
		],
	},
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
};

export const UnloadedProjectChatDragMutesChats: Story = {
	args: ProjectChatWithoutLoadedProject.args,
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
	play: async ({ canvasElement }) => {
		await startKeyboardDrag(canvasElement, /Chat in an unloaded project/);
	},
};

export const ProjectsLoading: Story = {
	args: { chats: mockProjectChats },
	beforeEach: () => {
		spyOn(API.experimental, "getChatProjectSummaries").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

/** Shared chats with a project wait for the summaries, like the user's own. */
export const ProjectsLoadingWithSharedChats: Story = {
	args: {
		sidebarFilters: ownAndSharedSidebarFilters,
		chats: [
			mockLooseChat,
			mockSharedPinnedProjectChat,
			buildChat({
				...mockSharedPinnedProjectChat,
				id: "shared-loose-chat",
				title: "Shared chat",
				project_id: undefined,
				pin_order: 0,
			}),
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getChatProjectSummaries").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const ProjectsLoadError: Story = {
	args: { chats: mockProjectChats },
	beforeEach: () => {
		spyOn(API.experimental, "getChatProjectSummaries").mockRejectedValue(
			mockApiError({ message: "Failed to load projects." }),
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByRole("button", { name: "Retry" });
	},
};

const mockEmojiProject: TypesGen.ChatProject = {
	...MockChatProject,
	icon: "/emojis/1f680.png",
};

export const ProjectFolderEmptyWithEmojiIcon: Story = {
	args: { chats: [buildChat({ id: "loose-chat", title: "Loose chat" })] },
	parameters: {
		queries: [
			{ key: chatProjectsKey, data: [mockEmojiProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
			{ key: launchFolderChatsKey, data: { pages: [[]], pageParams: [0] } },
		],
		reactRouter: reactRouterParameters({
			location: {
				path: `/agents/projects/${mockEmojiProject.id}`,
				pathParams: { projectId: mockEmojiProject.id },
			},
			routing: agentsRouting,
		}),
	},
};

// Only the owner of an unarchived root chat can move it, so the next three
// menus have no Move to project.
export const ArchivedChatMenuHasNoMoveToProject: Story = {
	args: {
		chats: [
			buildChat({
				id: "archived-no-move",
				title: "Archived chat",
				organization_id: MockChatProject.organization_id,
				archived: true,
			}),
		],
		sidebarFilters: { ...defaultSidebarFilters, archiveStatus: "archived" },
	},
	parameters: {
		queries: [{ key: chatProjectsKey, data: [MockChatProject] }],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", {
				name: "Open actions for Archived chat",
			}),
		);
		await within(document.body).findByRole("menuitem", {
			name: "Unarchive agent",
		});
	},
};

export const SharedChatMenuHasNoMoveToProject: Story = {
	args: {
		chats: [
			buildChat({
				id: "shared-no-move",
				title: "Shared chat",
				organization_id: MockChatProject.organization_id,
				owner_id: "sharing-user",
				owner_name: "Sharing User",
				owner_username: "sharing-user",
				shared: true,
			}),
		],
	},
	parameters: {
		queries: [{ key: chatProjectsKey, data: [MockChatProject] }],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", {
				name: "Open actions for Shared chat",
			}),
		);
		await within(document.body).findByRole("menuitem", { name: "Copy ID" });
	},
};

export const ChildChatMenuHasNoMoveToProject: Story = {
	args: {
		chats: [
			buildChat({
				id: "root-no-move",
				title: "Root chat",
				organization_id: MockChatProject.organization_id,
				children: [
					buildChat({
						id: "child-no-move",
						title: "Child chat",
						organization_id: MockChatProject.organization_id,
						parent_chat_id: "root-no-move",
						root_chat_id: "root-no-move",
					}),
				],
			}),
		],
	},
	parameters: {
		queries: [{ key: chatProjectsKey, data: [MockChatProject] }],
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/child-no-move",
				pathParams: { agentId: "child-no-move" },
			},
			routing: agentsRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", {
				name: "Open actions for Child chat",
			}),
		);
		await within(document.body).findByRole("menuitem", { name: "Copy ID" });
	},
};

export const MoveToProjectOffWhileSubagentRuns: Story = {
	args: IdleParentWithRunningChild.args,
	parameters: {
		queries: [{ key: chatProjectsKey, data: [MockChatProject] }],
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", {
				name: "Open actions for Idle parent agent",
			}),
		);
		(await screen.findByRole("menuitem", { name: "Move to project" })).focus();
	},
};
