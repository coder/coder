import type { Meta, StoryObj } from "@storybook/react-vite";
import { Navigate } from "react-router";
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
import { getAuthorizationKey } from "#/api/queries/authCheck";
import {
	chatAutomationKey,
	chatAutomationPermissionKey,
	chatAutomationPermissionsKey,
	chatAutomationsKey,
} from "#/api/queries/chatAutomations";
import {
	chatProjectSummariesKey,
	chatProjectsKey,
} from "#/api/queries/chatProjects";
import {
	chatEntityKey,
	chatPromptsKey,
	chatStoreKey,
	organizationChatModelsKey,
} from "#/api/queries/chats";
import { permittedOrganizationsKey } from "#/api/queries/organizations";
import {
	meAISpendKey,
	meOrganizationsAISpendKey,
	preferenceSettingsKey,
} from "#/api/queries/users";
import type * as TypesGen from "#/api/typesGenerated";
import type { Chat } from "#/api/typesGenerated";
import { debugWorkspaceBuildSearchParam } from "#/modules/workspaces/workspaceBuildDebugLink";
import {
	MockAdvisorConfig,
	MockChat,
	MockChatAutomation,
	MockEventChatAutomation,
	MockMCPServerConfig,
	MockNewChatAutomation,
} from "#/testHelpers/chatEntities";
import {
	MockChatModelProviderDescriptor,
	MockDefaultChatModel,
	MockUnsetUserChatPersonalModelOverrides,
} from "#/testHelpers/chatModels";
import {
	MockAIProviderOpenAI,
	MockBuildInfo,
	MockChatProject,
	MockChatProjectACL,
	MockChatProjectSummary,
	MockDefaultOrganization,
	MockFailedWorkspaceBuild,
	MockNoPermissions,
	MockOrganization2,
	MockPermissions,
	MockUnsetChatProjectInstructions,
	MockUserAISpendStatus,
	MockUserMember,
	MockUserOrganizationsAISpendStatus,
	MockUserOwner,
	MockUserPreferenceSettings,
	MockWorkspaceQuota,
	mockApiError,
} from "#/testHelpers/entities";
import { pixelWithPhone } from "#/testHelpers/pixel";
import { MockOrganizationSkillPreferences } from "#/testHelpers/skills";
import {
	withAuthProvider,
	withDashboardProvider,
	withProxyProvider,
	withWebSocket,
} from "#/testHelpers/storybook";
import { CoderAgentsPageView } from "../AISettingsPage/CoderAgentsPage/CoderAgentsPageView";
import AgentAutomationsPage from "./AgentAutomationsPage/AgentAutomationsPage";
import AgentChatPage from "./AgentChatPage/AgentChatPage";
import AgentCreateAutomationPage from "./AgentCreateAutomationPage/AgentCreateAutomationPage";
import AgentCreatePage from "./AgentCreatePage/AgentCreatePage";
import AgentEditAutomationPage from "./AgentEditAutomationPage";
import AgentSettingsCompactionPage from "./AgentSettingsPage/AgentSettingsCompactionPage/AgentSettingsCompactionPage";
import AgentSettingsGeneralPage from "./AgentSettingsPage/AgentSettingsGeneralPage/AgentSettingsGeneralPage";
import AgentSettingsLayout from "./AgentSettingsPage/AgentSettingsLayout";
import AgentsPageLayout from "./AgentsPageLayout";
import { emptyInputStorageKey } from "./components/AgentCreateForm";
import { buildLoadedChatStore } from "./components/ChatConversation/storyFixtures";
import {
	AGENTS_MAIN_PANEL_MIN_WIDTH,
	clampLeftSidebarWidth,
	getLeftSidebarMaxWidth,
	LEFT_SIDEBAR_DEFAULT_WIDTH,
	LEFT_SIDEBAR_KEYBOARD_RESIZE_STEP,
	LEFT_SIDEBAR_MIN_WIDTH,
	LEFT_SIDEBAR_STORAGE_KEY,
} from "./components/ChatsSidebar/sidebarWidth";
import { ChatTopBar } from "./components/ChatTopBar";
import { RIGHT_PANEL_OPEN_KEY } from "./components/RightPanel/RightPanel";
import ProjectsPage from "./ProjectsPage/ProjectsPage";
import { buildAgentAutomationEditPath } from "./utils/navigation";

const mockChatProvider: TypesGen.AIProvider = {
	...MockAIProviderOpenAI,
	id: MockChatModelProviderDescriptor.id,
	enabled: true,
};

const defaultModelID = "model-config-1";

const defaultModels: TypesGen.ChatModel[] = [
	{
		id: defaultModelID,
		organization_id: "my-organization-id",
		ai_provider_id: mockChatProvider.id,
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

const mockDefaultOrganizationMCPServer: TypesGen.MCPServerConfig = {
	...MockMCPServerConfig,
	id: "mcp-default-organization",
	display_name: "Default organization MCP",
	slug: "default-organization-mcp",
};

const mockSecondOrganizationMCPServer: TypesGen.MCPServerConfig = {
	...MockMCPServerConfig,
	id: "mcp-second-organization",
	display_name: "Second organization MCP",
	slug: "second-organization-mcp",
};

const oneWeekAgo = new Date(Date.now() - 7 * 24 * 60 * 60 * 1000).toISOString();
const todayTimestamp = new Date().toISOString();

const buildChat = (overrides: Partial<Chat> = {}): Chat => ({
	...MockChat,
	id: "chat-default",
	last_model_config_id: defaultModels[0].id,
	created_at: oneWeekAgo,
	updated_at: oneWeekAgo,
	...overrides,
});

const AgentsRouteElement = () => (
	<CoderAgentsPageView
		organization={undefined}
		organizations={[]}
		onSelectOrganization={fn()}
		requestedOrganizationDenied={false}
		isOrganizationAccessLoading={false}
		canEditDeploymentConfig
		adminOverridesData={{ allow_users: false }}
		onSaveAdminOverrides={fn()}
		isSavingAdminOverrides={false}
		isSaveAdminOverridesError={false}
		advisorConfigData={MockAdvisorConfig}
		isAdvisorConfigLoading={false}
		isAdvisorConfigFetching={false}
		isAdvisorConfigLoadError={false}
		onSaveAdvisorConfig={fn()}
		isSavingAdvisorConfig={false}
		isSaveAdvisorConfigError={false}
		saveAdvisorConfigError={undefined}
	/>
);

const agentsRouting = {
	path: "/agents",
	useStoryElement: true,
	children: [
		{
			path: "settings",
			element: <AgentSettingsLayout />,
			children: [
				{ index: true, element: <AgentSettingsGeneralPage /> },
				{ path: "general", element: <AgentSettingsGeneralPage /> },
				{ path: "compaction", element: <AgentSettingsCompactionPage /> },
				{
					path: "instructions",
					element: <Navigate to="/ai/settings/instructions" replace />,
				},
				{
					path: "lifecycle",
					element: <Navigate to="/ai/settings/lifecycle" replace />,
				},
				{
					path: "admin",
					element: <Navigate to="/ai/settings/coder-agents" replace />,
				},
				{
					path: "agents",
					element: <Navigate to="/ai/settings/coder-agents" replace />,
				},
				{
					path: "coder-agents",
					element: <Navigate to="/ai/settings/coder-agents" replace />,
				},
			],
		},
		{ path: "projects", element: <ProjectsPage /> },
		{ path: "automations", element: <AgentAutomationsPage /> },
		{
			path: "automations/:organizationId/:automationId/edit",
			element: <AgentEditAutomationPage />,
		},
		{ path: "automations/new", element: <AgentCreateAutomationPage /> },
		{ path: "projects/:projectId", element: <AgentCreatePage /> },
		{ path: ":agentId", element: <div /> },
		{ index: true, element: <AgentCreatePage /> },
	],
};

const aiSettingsRouting = {
	path: "/ai/settings",
	children: [{ path: "coder-agents", element: <AgentsRouteElement /> }],
};

const setInnerWidthForStory = (width: number) => {
	const descriptor = Object.getOwnPropertyDescriptor(globalThis, "innerWidth");
	Object.defineProperty(globalThis, "innerWidth", {
		configurable: true,
		value: width,
	});

	return () => {
		if (descriptor) {
			Object.defineProperty(globalThis, "innerWidth", descriptor);
			return;
		}

		Reflect.deleteProperty(globalThis, "innerWidth");
	};
};

const AgentTopBarRouteElement = () => {
	return (
		<ChatTopBar
			chat={{ ...MockChat, title: "Collapsed sidebar agent" }}
			panel={{ showSidebarPanel: false, onToggleSidebar: fn() }}
		/>
	);
};

const ChatPaneMinimumRouteElement = () => (
	<div
		data-testid="agents-chat-panel"
		className="flex h-full min-h-0 flex-1 flex-col bg-surface-primary"
		style={{ minWidth: AGENTS_MAIN_PANEL_MIN_WIDTH }}
	>
		<div className="mt-auto px-4 pb-3">
			<div
				data-testid="chat-composer"
				className="flex items-center justify-between rounded-2xl border border-border/80 bg-surface-secondary/45 p-2"
			>
				<span className="truncate text-xs text-content-secondary">
					Chat message
				</span>
				<button
					type="button"
					className="size-7 shrink-0 rounded-full bg-content-link text-content-invert"
				>
					Send
				</button>
			</div>
		</div>
	</div>
);

const agentsWithChatPaneMinimumRouting = {
	...agentsRouting,
	children: agentsRouting.children.map((route) =>
		"path" in route && route.path === ":agentId"
			? { ...route, element: <ChatPaneMinimumRouteElement /> }
			: route,
	),
};

const agentsWithChatTopBarRouting = {
	...agentsRouting,
	children: agentsRouting.children.map((route) =>
		"path" in route && route.path === ":agentId"
			? { ...route, element: <AgentTopBarRouteElement /> }
			: route,
	),
};

const meta: Meta<typeof AgentsPageLayout> = {
	title: "pages/AgentsPage/AgentsPageLayout",
	component: AgentsPageLayout,
	// The mobile header's section switcher reads the workspace proxy, which
	// RequireAuth provides in the app.
	decorators: [
		withAuthProvider,
		withDashboardProvider,
		withWebSocket,
		withProxyProvider(),
	],
	parameters: {
		layout: "fullscreen",
		// The layout opens a chat-watch WebSocket on mount. An empty
		// event list gives an inert socket that never emits.
		webSocket: [],
		user: MockUserOwner,
		permissions: MockPermissions,
		reactRouter: reactRouterParameters({
			location: { path: "/agents" },
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
	args: {},
	beforeEach: () => {
		localStorage.removeItem(LEFT_SIDEBAR_STORAGE_KEY);
		localStorage.removeItem(emptyInputStorageKey);
		// Mocks for the queries AgentsPageLayout runs for the sidebar.
		spyOn(API, "getBuildInfo").mockResolvedValue(MockBuildInfo);
		spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		spyOn(API, "getAIProviders").mockResolvedValue([mockChatProvider]);
		spyOn(API, "getWorkspaceQuota").mockResolvedValue(MockWorkspaceQuota);
		spyOn(API.experimental, "getChats").mockResolvedValue([]);
		spyOn(API.experimental, "getChatProjects").mockResolvedValue([]);
		spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue([]);
		// Seeded automation data still refetches on the polling interval.
		spyOn(API.experimental, "getChatAutomations").mockResolvedValue([
			MockChatAutomation,
			MockNewChatAutomation,
		]);
		spyOn(
			API.experimental,
			"getUserChatPersonalModelOverrides",
		).mockResolvedValue({
			...MockUnsetUserChatPersonalModelOverrides,
			enabled: false,
		});
		spyOn(API, "getWorkspaces").mockResolvedValue({
			workspaces: [],
			count: 0,
		});
		spyOn(API.experimental, "getChatSystemPrompt").mockResolvedValue({
			system_prompt: "",
			include_default_system_prompt: true,
			default_system_prompt: "You are Coder, an AI coding assistant...",
		});
		spyOn(API.experimental, "updateChatSystemPrompt").mockResolvedValue();
		spyOn(API.experimental, "getUserChatCustomPrompt").mockResolvedValue({
			custom_prompt: "",
		});
		spyOn(API.experimental, "updateUserChatCustomPrompt").mockResolvedValue({
			custom_prompt: "",
		});
		// Mocks for child route pages that fetch their own data.
		spyOn(API.experimental, "getChatModels").mockImplementation(
			async (organizationId) => ({
				models: [
					{
						...defaultModels[0],
						id:
							organizationId === MockDefaultOrganization.id
								? defaultModelID
								: `${defaultModelID}-${organizationId}`,
						organization_id: organizationId,
					},
				],
				providers: [MockChatModelProviderDescriptor],
				unsupported_providers: [],
			}),
		);
		spyOn(API.experimental, "getUserAIProviderKeyConfigs").mockResolvedValue([
			{
				provider: {
					id: mockChatProvider.id,
					type: "openai",
					name: "openai",
					display_name: "OpenAI",
					icon: "",
					enabled: true,
					deleted: false,
				},
				has_user_api_key: false,
				has_provider_api_key: true,
				byok_enabled: true,
			},
		]);
		spyOn(API.experimental, "getMCPServerConfigs").mockResolvedValue([]);
		spyOn(API.experimental, "getChatDebugLogging").mockResolvedValue({
			allow_users: false,
			forced_by_deployment: false,
		});
		spyOn(API.experimental, "updateChatDebugLogging").mockResolvedValue();
		spyOn(API.experimental, "getUserChatDebugLogging").mockResolvedValue({
			debug_logging_enabled: false,
			forced_by_deployment: false,
			user_toggle_allowed: false,
		});
		spyOn(API.experimental, "updateUserChatDebugLogging").mockResolvedValue();
		spyOn(API.experimental, "getChatPlanModeInstructions").mockResolvedValue({
			plan_mode_instructions: "",
		});
		spyOn(
			API.experimental,
			"updateChatPlanModeInstructions",
		).mockResolvedValue();
		spyOn(
			API.experimental,
			"getUserChatCompactionThresholds",
		).mockResolvedValue({
			thresholds: [],
		});
		spyOn(
			API.experimental,
			"updateUserChatCompactionThreshold",
		).mockResolvedValue({
			model_config_id: defaultModelID,
			threshold_percent: 70,
		});
		spyOn(
			API.experimental,
			"deleteUserChatCompactionThreshold",
		).mockResolvedValue();
		spyOn(API.experimental, "getChatWorkspaceTTL").mockResolvedValue({
			workspace_ttl_ms: 0,
		});
		spyOn(API.experimental, "updateChatWorkspaceTTL").mockResolvedValue();
		spyOn(API.experimental, "getChatRetentionDays").mockResolvedValue({
			retention_days: 30,
		});
		spyOn(API.experimental, "updateChatRetentionDays").mockResolvedValue();

		spyOn(API, "getGroups").mockResolvedValue([]);
		spyOn(API, "checkAuthorization").mockResolvedValue({
			canShareChat: false,
		});
	},
};

export default meta;
type Story = StoryObj<typeof AgentsPageLayout>;

const mockChats = (chats: Chat[]) => {
	spyOn(API.experimental, "getChats").mockResolvedValue(chats);
};

export const Automations: Story = {
	parameters: {
		experiments: ["chat-automations"],
		queries: [
			{
				key: chatAutomationsKey(MockDefaultOrganization.id),
				data: [MockChatAutomation, MockNewChatAutomation],
			},
			{
				key: chatAutomationPermissionsKey([
					MockChatAutomation,
					MockNewChatAutomation,
				]),
				data: {
					[chatAutomationPermissionKey(MockChatAutomation, "run")]: true,
					[chatAutomationPermissionKey(MockChatAutomation, "update")]: true,
					[chatAutomationPermissionKey(MockChatAutomation, "delete")]: true,
					[chatAutomationPermissionKey(MockNewChatAutomation, "run")]: false,
					[chatAutomationPermissionKey(MockNewChatAutomation, "update")]: true,
					[chatAutomationPermissionKey(MockNewChatAutomation, "delete")]: true,
				},
			},
		],
		reactRouter: reactRouterParameters({
			location: { path: "/agents/automations" },
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
};

const createAutomationOrganizationsKey = permittedOrganizationsKey(
	{
		object: { resource_type: "chat_automation", owner_id: "me" },
		action: "create",
	},
	[MockDefaultOrganization],
);

export const CreateAutomationDefault: Story = {
	parameters: {
		experiments: ["chat-automations"],
		queries: [
			{
				key: createAutomationOrganizationsKey,
				data: [MockDefaultOrganization],
			},
			{
				key: organizationChatModelsKey(MockDefaultOrganization.id),
				data: {
					models: [MockDefaultChatModel],
					providers: [MockChatModelProviderDescriptor],
					unsupported_providers: [],
				},
			},
			{ key: chatProjectsKey, data: [MockChatProject] },
		],
		reactRouter: reactRouterParameters({
			location: { path: "/agents/automations/new" },
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
};

export const CreateAutomationMobile: Story = {
	...CreateAutomationDefault,
	parameters: {
		...CreateAutomationDefault.parameters,
		pixel: { matrix: pixelWithPhone },
	},
	globals: { viewport: { value: "iphone12", isRotated: false } },
};

export const CreateAutomationNoOrganizations: Story = {
	parameters: {
		experiments: ["chat-automations"],
		organizations: [],
		reactRouter: reactRouterParameters({
			location: { path: "/agents/automations/new" },
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
};

export const CreateAutomationResourceError: Story = {
	parameters: {
		experiments: ["chat-automations"],
		queries: [
			{
				key: createAutomationOrganizationsKey,
				data: [MockDefaultOrganization],
			},
			{ key: chatProjectsKey, data: [MockChatProject] },
		],
		reactRouter: reactRouterParameters({
			location: { path: "/agents/automations/new" },
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
	beforeEach: () => {
		spyOn(API.experimental, "getChatModels").mockRejectedValue(
			mockApiError({ message: "Models are temporarily unavailable." }),
		);
	},
	play: async ({ canvasElement }) => {
		await within(canvasElement).findByRole("button", {
			name: "Retry loading models",
		});
	},
};

const editAutomationParameters = {
	experiments: ["chat-automations"],
	reactRouter: reactRouterParameters({
		location: { path: buildAgentAutomationEditPath(MockNewChatAutomation) },
		routing: [agentsRouting, aiSettingsRouting],
	}),
};

export const EditAutomation: Story = {
	parameters: {
		user: MockUserMember,
		...editAutomationParameters,
		queries: [
			{
				key: chatAutomationKey(
					MockNewChatAutomation.organization_id,
					MockNewChatAutomation.id,
				),
				data: MockNewChatAutomation,
			},
			{
				key: chatAutomationPermissionsKey([MockNewChatAutomation]),
				data: {
					[chatAutomationPermissionKey(MockNewChatAutomation, "run")]: true,
					[chatAutomationPermissionKey(MockNewChatAutomation, "delete")]: true,
					[chatAutomationPermissionKey(MockNewChatAutomation, "update")]: true,
				},
			},
			{
				key: organizationChatModelsKey(MockNewChatAutomation.organization_id),
				data: {
					models: [MockDefaultChatModel],
					providers: [MockChatModelProviderDescriptor],
					unsupported_providers: [],
				},
			},
			{ key: chatProjectsKey, data: [MockChatProject] },
		],
	},
};

export const EditAutomationAsAdmin: Story = {
	parameters: {
		user: MockUserOwner,
		...editAutomationParameters,
		queries: [
			{
				key: chatAutomationKey(
					MockNewChatAutomation.organization_id,
					MockNewChatAutomation.id,
				),
				data: MockNewChatAutomation,
			},
			{
				key: chatAutomationPermissionsKey([MockNewChatAutomation]),
				data: {
					[chatAutomationPermissionKey(MockNewChatAutomation, "run")]: false,
					[chatAutomationPermissionKey(MockNewChatAutomation, "delete")]: true,
					[chatAutomationPermissionKey(MockNewChatAutomation, "update")]: true,
				},
			},
			{
				key: organizationChatModelsKey(MockNewChatAutomation.organization_id),
				data: {
					models: [MockDefaultChatModel],
					providers: [MockChatModelProviderDescriptor],
					unsupported_providers: [],
				},
			},
			{ key: chatProjectsKey, data: [MockChatProject] },
		],
	},
};

export const EditAutomationModified: Story = {
	...EditAutomation,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const prompt = await canvas.findByRole("textbox", { name: /^Prompt/ });
		await userEvent.clear(prompt);
		await userEvent.type(prompt, "Draft a weekly release summary.");
		await userEvent.tab();
	},
};

export const EditAutomationActions: Story = {
	...EditAutomation,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("button", {
				name: "Automation actions",
			}),
		);
	},
};

export const EditAutomationReadOnly: Story = {
	parameters: {
		experiments: ["chat-automations"],
		reactRouter: reactRouterParameters({
			location: { path: buildAgentAutomationEditPath(MockChatAutomation) },
			routing: [agentsRouting, aiSettingsRouting],
		}),
		queries: [
			{
				key: chatAutomationKey(
					MockChatAutomation.organization_id,
					MockChatAutomation.id,
				),
				data: MockChatAutomation,
			},
			{
				key: chatAutomationPermissionsKey([MockChatAutomation]),
				data: {
					[chatAutomationPermissionKey(MockChatAutomation, "run")]: false,
					[chatAutomationPermissionKey(MockChatAutomation, "delete")]: false,
					[chatAutomationPermissionKey(MockChatAutomation, "update")]: false,
				},
			},
		],
	},
};

export const EditAutomationLoading: Story = {
	parameters: editAutomationParameters,
	beforeEach: () => {
		spyOn(API.experimental, "getChatAutomation").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const EditAutomationLoadError: Story = {
	parameters: editAutomationParameters,
	beforeEach: () => {
		spyOn(API.experimental, "getChatAutomation").mockRejectedValue(
			mockApiError({ message: "Failed to load automation." }),
		);
	},
	play: async ({ canvasElement }) => {
		await within(canvasElement).findByRole("button", { name: /Retry/i });
	},
};

export const EditEventAutomationMobile: Story = {
	globals: { viewport: { value: "iphone12", isRotated: false } },
	parameters: {
		pixel: { matrix: pixelWithPhone },
		experiments: ["chat-automations"],
		queries: [
			{
				key: chatAutomationKey(
					MockEventChatAutomation.organization_id,
					MockEventChatAutomation.id,
				),
				data: MockEventChatAutomation,
			},
			{
				key: chatAutomationPermissionsKey([MockEventChatAutomation]),
				data: {
					[chatAutomationPermissionKey(MockEventChatAutomation, "run")]: true,
					[chatAutomationPermissionKey(MockEventChatAutomation, "delete")]:
						true,
					[chatAutomationPermissionKey(MockEventChatAutomation, "update")]:
						true,
				},
			},
		],
		reactRouter: reactRouterParameters({
			location: { path: buildAgentAutomationEditPath(MockEventChatAutomation) },
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
};

export const CreateAutomationPendingNavigation: Story = {
	...CreateAutomationDefault,
	beforeEach: () => {
		spyOn(API.experimental, "createChatAutomation").mockReturnValue(
			new Promise(() => {}),
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.type(
			await canvas.findByRole("textbox", { name: /^Name\b/ }),
			"Daily review",
		);
		await userEvent.type(
			canvas.getByRole("textbox", { name: /^Prompt\b/ }),
			"Summarize the open pull requests.",
		);
		await userEvent.click(canvas.getByRole("combobox", { name: /^Model\b/ }));
		await userEvent.click(
			await screen.findByRole("option", { name: /gpt-5/i }),
		);
		await userEvent.click(
			canvas.getByRole("button", { name: "Create automation" }),
		);
		await userEvent.click(canvas.getByRole("link", { name: "Automations" }));
	},
};

export const CreateAutomationUnsavedDraft: Story = {
	...CreateAutomationDefault,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.type(
			await canvas.findByRole("textbox", { name: /^Name\b/ }),
			"Daily review",
		);
		await userEvent.click(canvas.getByRole("button", { name: "Cancel" }));
	},
};

export const AutomationsMobile: Story = {
	...Automations,
	globals: { viewport: { value: "iphone12", isRotated: false } },
};

export const AutomationDeleteConfirmation: Story = {
	...Automations,
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: `More actions for ${MockChatAutomation.name}`,
			}),
		);
		await userEvent.click(
			await screen.findByRole("menuitem", { name: "Delete…" }),
		);
	},
};

export const AutomationDeleting: Story = {
	...Automations,
	beforeEach: () => {
		spyOn(API.experimental, "deleteChatAutomation").mockReturnValue(
			new Promise(() => {}),
		);
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			within(canvasElement).getByRole("button", {
				name: `More actions for ${MockChatAutomation.name}`,
			}),
		);
		await userEvent.click(
			await screen.findByRole("menuitem", { name: "Delete…" }),
		);
		const dialog = within(
			await screen.findByRole("dialog", { name: "Delete automation" }),
		);
		await userEvent.type(
			dialog.getByRole("textbox", { name: "Name of the automation to delete" }),
			MockChatAutomation.name,
		);
		await userEvent.click(dialog.getByRole("button", { name: "Delete" }));
	},
};

const mockLongMobileChatList = () => {
	mockChats(
		Array.from({ length: 18 }, (_, index) =>
			buildChat({
				id: `mobile-chat-${index + 1}`,
				title: `Mobile chat ${index + 1}`,
				status: "waiting",
				updated_at: todayTimestamp,
			}),
		),
	);
};

export const EmptyState: Story = {
	play: async () => {
		await waitFor(() => {
			expect(API.experimental.getMCPServerConfigs).toHaveBeenCalledWith(
				MockDefaultOrganization.id,
			);
		});
	},
};

export const OrganizationScopedMCPServers: Story = {
	parameters: {
		showOrganizations: true,
		organizations: [MockDefaultOrganization, MockOrganization2],
		queries: [
			{
				key: permittedOrganizationsKey({
					object: { resource_type: "chat", owner_id: "me" },
					action: "create",
				}),
				data: [MockDefaultOrganization, MockOrganization2],
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getMCPServerConfigs").mockImplementation(
			async (organization) =>
				organization === MockDefaultOrganization.id
					? [mockDefaultOrganizationMCPServer]
					: [mockSecondOrganizationMCPServer],
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		await userEvent.click(
			await canvas.findByRole("button", {
				name: `Organization: ${MockDefaultOrganization.display_name}`,
			}),
		);
		await userEvent.click(
			await body.findByRole("option", {
				name: MockOrganization2.display_name,
			}),
		);
		await userEvent.click(canvas.getByRole("button", { name: "More options" }));
		await userEvent.click(
			await body.findByRole("button", { name: /MCP servers/ }),
		);
		await body.findAllByText("Second organization MCP");
	},
};

export const WithChatList: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-1",
				title: "Refactor authentication module",
				status: "waiting",
				updated_at: todayTimestamp,
			}),
			buildChat({
				id: "chat-2",
				title: "Add unit tests for API layer",
				status: "running",
				updated_at: todayTimestamp,
			}),
			buildChat({
				id: "chat-3",
				title: "Fix database migration issue",
				status: "error",
				last_error: {
					message: "Connection timeout",
					kind: "generic",
					retryable: false,
				},
				updated_at: todayTimestamp,
			}),
			buildChat({
				id: "chat-4",
				title: "Update CI/CD pipeline config",
				status: "waiting",
				updated_at: todayTimestamp,
			}),
			buildChat({
				id: "chat-5",
				title: "Implement WebSocket handler",
				status: "requires_action",
				updated_at: todayTimestamp,
			}),
			buildChat({
				id: "chat-6",
				title: "Debug memory leak in worker",
				status: "interrupting",
				updated_at: todayTimestamp,
			}),
		]);
	},
};

// The chat list fills the short mobile viewport. New opens the composer screen.
export const ShortMobileViewport: Story = {
	beforeEach: WithChatList.beforeEach,
	decorators: [
		(Story) => (
			<div style={{ height: 256, width: 320 }}>
				<Story />
			</div>
		),
	],
	parameters: {
		viewport: { defaultViewport: "mobile1" },
		pixel: { matrix: { viewports: ["phone"] } },
	},
};

export const MobileChatList640: Story = {
	beforeEach: mockLongMobileChatList,
	decorators: [
		(Story) => (
			<div className="h-[640px] w-[320px]">
				<Story />
			</div>
		),
	],
	parameters: {
		viewport: { defaultViewport: "mobile1" },
		pixel: { matrix: { viewports: ["phone"] } },
	},
};

export const ShortMobileChatListScrolledToEnd256: Story = {
	beforeEach: mockLongMobileChatList,
	decorators: [
		(Story) => (
			<div className="h-[256px] w-[320px]">
				<Story />
			</div>
		),
	],
	parameters: {
		viewport: { defaultViewport: "mobile1" },
		pixel: { matrix: { viewports: ["phone"] } },
	},
	play: async ({ canvasElement }) => {
		const chatList = await within(canvasElement).findByRole("region", {
			name: "Chat list",
		});
		chatList.scrollTop = chatList.scrollHeight;
	},
};

export const ShortMobileNewChatViewport: Story = {
	...ShortMobileViewport,
	parameters: {
		...ShortMobileViewport.parameters,
		reactRouter: reactRouterParameters({
			location: { path: "/agents", searchParams: { new: "1" } },
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
};

export const ShortMobileViewportUserMenu: Story = {
	...ShortMobileViewport,
	parameters: {
		...ShortMobileViewport.parameters,
		features: ["aibridge"],
		queries: [
			{ key: meAISpendKey, data: MockUserAISpendStatus },
			{
				key: meOrganizationsAISpendKey,
				data: MockUserOrganizationsAISpendStatus,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const userMenu = await canvas.findByRole("button", { name: /^User menu/ });
		// The header sits at the top of the scrolling page on a short screen.
		userMenu.scrollIntoView();
		await userEvent.click(userMenu);
	},
};

export const ResizableSidebar: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-resize",
				title: "Resizable sidebar agent",
				updated_at: todayTimestamp,
			}),
		]);
	},
	parameters: {
		viewport: { defaultViewport: "ipad" },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const sidebar = canvas.getByTestId("agents-sidebar-panel");
		const handle = canvas.getByRole("separator", {
			name: "Resize agents sidebar",
		});

		handle.setPointerCapture = () => {};
		handle.releasePointerCapture = () => {};
		handle.hasPointerCapture = () => true;

		const sidebarWidth = () =>
			sidebar.style.getPropertyValue("--agents-left-sidebar-width");
		// Synthetic pointer events default isPrimary to false; a real mouse
		// always reports true, and the handle ignores non-primary pointers.
		const pointer = { pointerId: 1, isPrimary: true };
		const dragSidebar = (fromX: number, toX: number) => {
			fireEvent.pointerDown(handle, { ...pointer, clientX: fromX });
			fireEvent.pointerMove(handle, { ...pointer, clientX: toX });
			fireEvent.pointerUp(handle, { ...pointer, clientX: toX });
		};

		const initialWidth = clampLeftSidebarWidth(LEFT_SIDEBAR_DEFAULT_WIDTH);
		const expandedWidth = Math.min(getLeftSidebarMaxWidth(), initialWidth + 40);

		await expect(handle).toBeVisible();
		await expect(handle).toHaveAttribute("aria-valuenow", String(initialWidth));
		await expect(sidebarWidth()).toBe(`${initialWidth}px`);

		dragSidebar(initialWidth, initialWidth + 40);
		await waitFor(() => {
			expect(sidebarWidth()).toBe(`${expandedWidth}px`);
		});

		dragSidebar(expandedWidth, 0);
		await waitFor(() => {
			expect(sidebarWidth()).toBe(`${LEFT_SIDEBAR_MIN_WIDTH}px`);
		});

		const maxWidth = getLeftSidebarMaxWidth();
		dragSidebar(LEFT_SIDEBAR_MIN_WIDTH, maxWidth + 1000);
		await waitFor(() => {
			expect(sidebarWidth()).toBe(`${maxWidth}px`);
		});
		await waitFor(() => {
			expect(localStorage.getItem(LEFT_SIDEBAR_STORAGE_KEY)).toBe(
				String(maxWidth),
			);
		});
	},
};

const persistedLeftSidebarWidth = 380;

export const PersistedResizableSidebarWidth: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-resize-persisted",
				title: "Persisted sidebar width agent",
				updated_at: todayTimestamp,
			}),
		]);
	},
	decorators: [
		(Story) => {
			localStorage.setItem(
				LEFT_SIDEBAR_STORAGE_KEY,
				String(persistedLeftSidebarWidth),
			);
			return <Story />;
		},
	],
	parameters: {
		viewport: { defaultViewport: "ipad" },
	},
};

const narrowAgentsLayoutWidth = 720;

export const WideSidebarPreservesChatPaneWidth: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-wide-sidebar",
				title: "Wide sidebar agent",
				updated_at: todayTimestamp,
			}),
		]);
		localStorage.setItem(LEFT_SIDEBAR_STORAGE_KEY, "660");
		return setInnerWidthForStory(narrowAgentsLayoutWidth);
	},
	decorators: [
		(Story) => (
			<div
				style={{
					height: "100vh",
					overflow: "hidden",
					width: narrowAgentsLayoutWidth,
				}}
			>
				<Story />
			</div>
		),
	],
	parameters: {
		viewport: { defaultViewport: "desktopZoom200" },
		// CLEANUP: this desktop-at-200%-zoom snapshot still uses the Chromatic
		// viewport param; migrate it to a pixel viewport.
		chromatic: { viewports: [720] },
		reactRouter: reactRouterParameters({
			location: { path: "/agents/chat-wide-sidebar" },
			routing: agentsWithChatPaneMinimumRouting,
		}),
	},
};

export const ResizableSidebarKeyboard: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-resize-keyboard",
				title: "Keyboard resizable sidebar agent",
				updated_at: todayTimestamp,
			}),
		]);
	},
	parameters: {
		viewport: { defaultViewport: "ipad" },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const sidebar = canvas.getByTestId("agents-sidebar-panel");
		const handle = canvas.getByRole("separator", {
			name: "Resize agents sidebar",
		});
		const sidebarWidth = () =>
			sidebar.style.getPropertyValue("--agents-left-sidebar-width");
		const initialWidth = clampLeftSidebarWidth(LEFT_SIDEBAR_DEFAULT_WIDTH);
		const keyboardExpandedWidth = Math.min(
			getLeftSidebarMaxWidth(),
			initialWidth + LEFT_SIDEBAR_KEYBOARD_RESIZE_STEP,
		);
		const maxWidth = getLeftSidebarMaxWidth();

		handle.focus();
		await expect(handle).toHaveFocus();

		fireEvent.keyDown(handle, { key: "ArrowRight" });
		await waitFor(() => {
			expect(sidebarWidth()).toBe(`${keyboardExpandedWidth}px`);
			expect(handle).toHaveAttribute(
				"aria-valuenow",
				String(keyboardExpandedWidth),
			);
		});

		fireEvent.keyDown(handle, { key: "Home" });
		await waitFor(() => {
			expect(sidebarWidth()).toBe(`${LEFT_SIDEBAR_MIN_WIDTH}px`);
			expect(handle).toHaveAttribute(
				"aria-valuenow",
				String(LEFT_SIDEBAR_MIN_WIDTH),
			);
		});

		fireEvent.keyDown(handle, { key: "ArrowLeft" });
		await waitFor(() => {
			expect(sidebarWidth()).toBe(`${LEFT_SIDEBAR_MIN_WIDTH}px`);
			expect(handle).toHaveAttribute(
				"aria-valuenow",
				String(LEFT_SIDEBAR_MIN_WIDTH),
			);
		});

		fireEvent.keyDown(handle, { key: "End" });
		await waitFor(() => {
			expect(sidebarWidth()).toBe(`${maxWidth}px`);
			expect(handle).toHaveAttribute("aria-valuenow", String(maxWidth));
		});
		await waitFor(() => {
			expect(localStorage.getItem(LEFT_SIDEBAR_STORAGE_KEY)).toBe(
				String(maxWidth),
			);
		});
	},
};

// At the minimum width, so the menu also shows "Decrease width" disabled.
export const ResizableSidebarContextMenu: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-resize-menu",
				title: "Resize menu agent",
				updated_at: todayTimestamp,
			}),
		]);
		localStorage.setItem(
			LEFT_SIDEBAR_STORAGE_KEY,
			String(LEFT_SIDEBAR_MIN_WIDTH),
		);
	},
	parameters: {
		viewport: { defaultViewport: "ipad" },
	},
	play: async ({ canvasElement }) => {
		const handle = within(canvasElement).getByRole("separator", {
			name: "Resize agents sidebar",
		});
		fireEvent.contextMenu(handle, {
			clientX: handle.getBoundingClientRect().left,
			clientY: 120,
		});
		await screen.findByRole("menuitem", { name: "Reset width" });
	},
};

// The layout never resolves the chats query, so the sidebar stays
// in its loading state.
export const LoadingChats: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getChats").mockReturnValue(new Promise(() => {}));
	},
};

export const ChatsLoadError: Story = {
	beforeEach: () => {
		spyOn(API.experimental, "getChats").mockRejectedValue(
			new Error("Failed to fetch chats"),
		);
	},
};

// The collapsed state is internal to the layout; drive it through the UI.
export const SidebarCollapsed: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-1",
				title: "Collapsed sidebar agent",
				updated_at: todayTimestamp,
			}),
		]);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Toggle sidebar" }),
		);
		await canvas.findByRole("button", {
			name: "Toggle sidebar",
			expanded: false,
		});
	},
};

export const CollapsedSidebarZoom200DesktopWithAgent: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-1",
				title: "Collapsed sidebar agent",
				updated_at: todayTimestamp,
			}),
		]);
	},
	parameters: {
		viewport: { defaultViewport: "desktopZoom200" },
		// CLEANUP: this desktop-at-200%-zoom snapshot still uses the Chromatic
		// viewport param; migrate it to a pixel viewport.
		chromatic: { viewports: [720] },
		reactRouter: reactRouterParameters({
			location: { path: "/agents/chat-1" },
			routing: agentsWithChatTopBarRouting,
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Toggle sidebar" }),
		);
		await canvas.findByRole("button", {
			name: "Toggle sidebar",
			expanded: false,
		});
	},
};

export const WithAgentSelected: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-1",
				title: "Selected agent",
				status: "running",
				updated_at: todayTimestamp,
			}),
			buildChat({
				id: "chat-2",
				title: "Another agent",
				updated_at: todayTimestamp,
			}),
		]);
	},
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents/chat-1",
				pathParams: { agentId: "chat-1" },
			},
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
};

// ---------------------------------------------------------------------------
// Watch-event archive semantics: these stories mount the real AgentChatPage
// under the layout's :agentId route so the layout's chat-watch socket drives
// the page through the production watch path.
// ---------------------------------------------------------------------------

const agentsWithAgentChatPageRouting = {
	...agentsRouting,
	children: agentsRouting.children.map((route) =>
		"path" in route && route.path === ":agentId"
			? { ...route, element: <AgentChatPage /> }
			: route,
	),
};

const WATCHED_CHAT_ID = "chat-watched";

// MockChat is owned by MockUserOwner, so the page renders the owner view
// instead of the other-user banner. Archived chats hide the composer.
const watchedChat = (overrides: Partial<Chat> = {}): Chat => ({
	...MockChat,
	id: WATCHED_CHAT_ID,
	title: "Watched agent",
	last_model_config_id: defaultModelID,
	created_at: oneWeekAgo,
	updated_at: oneWeekAgo,
	...overrides,
});

const watchedChatQueries = (chat: Chat) => [
	{ key: chatEntityKey(chat.id), data: chat },
	{
		key: chatStoreKey(chat.id),
		data: () =>
			buildLoadedChatStore(chat.id, {
				messages: [],
				queued_messages: [],
				has_more: false,
			}),
	},
	{ key: chatPromptsKey(chat.id), data: { prompts: [] } },
	{ key: preferenceSettingsKey, data: MockUserPreferenceSettings },
	{
		key: getAuthorizationKey({
			checks: {
				canShareChat: {
					object: {
						resource_type: "chat",
						owner_id: chat.owner_id,
						organization_id: chat.organization_id,
					},
					action: "share",
				},
			},
		}),
		data: { canShareChat: true },
	},
];

const chatWatchEvent = (kind: TypesGen.ChatWatchEventKind, chat: Chat) => ({
	event: "message" as const,
	data: JSON.stringify({ kind, chat } satisfies TypesGen.ChatWatchEvent),
});

const watchedChatPageParameters = (
	chat: Chat,
	watchEvents: readonly ReturnType<typeof chatWatchEvent>[],
) => ({
	queries: watchedChatQueries(chat),
	webSocket: {
		"/chats/watch": [...watchEvents],
	},
	reactRouter: reactRouterParameters({
		location: {
			path: `/agents/${WATCHED_CHAT_ID}`,
			pathParams: { agentId: WATCHED_CHAT_ID },
		},
		routing: [agentsWithAgentChatPageRouting, aiSettingsRouting],
	}),
});

const mockAgentChatPageAPIs = () => {
	localStorage.removeItem(RIGHT_PANEL_OPEN_KEY);
	spyOn(API, "getApiKey").mockRejectedValue(new Error("missing API key"));
	spyOn(API.experimental, "updateChat").mockResolvedValue();
	spyOn(
		API.experimental,
		"getOrganizationChatModelOverrides",
	).mockResolvedValue({ overrides: [] });
	spyOn(API.experimental, "getUserSkills").mockResolvedValue([]);
	spyOn(API.experimental, "getOrganizationSkills").mockResolvedValue([]);
	spyOn(API.experimental, "getOrganizationSkillPreferences").mockResolvedValue(
		MockOrganizationSkillPreferences,
	);
	return () => localStorage.removeItem(RIGHT_PANEL_OPEN_KEY);
};

export const ArchiveWatchEventKeepsOpenChatMounted: Story = {
	beforeEach: () => {
		mockChats([watchedChat()]);
		return mockAgentChatPageAPIs();
	},
	parameters: watchedChatPageParameters(watchedChat(), [
		chatWatchEvent("deleted", watchedChat({ archived: true })),
	]),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByText("This agent has been archived and is read-only.");
	},
};

export const UnarchiveWatchEventRecoversArchivedChat: Story = {
	beforeEach: () => {
		mockChats([watchedChat({ archived: true })]);
		return mockAgentChatPageAPIs();
	},
	parameters: watchedChatPageParameters(watchedChat({ archived: true }), [
		chatWatchEvent("created", watchedChat({ archived: false })),
	]),
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByRole("textbox", { name: "Chat message" });
		await waitFor(
			() =>
				canvas.queryByText("This agent has been archived and is read-only.") ===
				null,
		);
	},
};

// Error reasons surface via each chat's last_error, which the
// layout turns into sidebar error badges.
export const WithErrorReasons: Story = {
	beforeEach: () => {
		mockChats([
			buildChat({
				id: "chat-1",
				title: "Rate limited agent",
				status: "error",
				last_error: {
					kind: "generic",
					message: "Model rate limited",
					retryable: false,
				},
				updated_at: todayTimestamp,
			}),
			buildChat({
				id: "chat-2",
				title: "Healthy agent",
				status: "running",
				updated_at: todayTimestamp,
			}),
			buildChat({
				id: "chat-3",
				title: "Another errored agent",
				status: "error",
				last_error: {
					kind: "generic",
					message: "Context window exceeded",
					retryable: false,
				},
				updated_at: todayTimestamp,
			}),
		]);
	},
};

const openSettingsView = async (canvasElement: HTMLElement) => {
	const canvas = within(canvasElement);
	await userEvent.click(await canvas.findByRole("link", { name: "Settings" }));
};

export const OpensSettingsForAdmins: Story = {
	play: async ({ canvasElement }) => {
		await openSettingsView(canvasElement);

		await screen.findByText("Personal preferences for your chat experience.");
	},
};

export const OpensSettingsForNonAdmins: Story = {
	parameters: {
		permissions: MockNoPermissions,
	},
	play: async ({ canvasElement }) => {
		await openSettingsView(canvasElement);

		await screen.findByText("Personal preferences for your chat experience.");
	},
};

export const OpensSettingsForOrgModelAdmins: Story = {
	parameters: {
		permissions: {
			...MockNoPermissions,
			editAnyChatModelConfig: true,
		},
	},
	play: async ({ canvasElement }) => {
		await openSettingsView(canvasElement);

		await screen.findByRole("link", {
			name: "Manage agents",
		});
	},
};

export const OpensAISettingsFromManageAgentsOnMobile: Story = {
	parameters: {
		viewport: { defaultViewport: "mobile1" },
		reactRouter: reactRouterParameters({
			location: { path: "/agents/settings" },
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
	play: async () => {
		const manageAgentsLink = await screen.findByRole("link", {
			name: "Manage agents",
		});

		await userEvent.click(manageAgentsLink);

		await screen.findByRole("heading", { name: "Coder Agents" });
	},
};

export const SettingsViewCoderAgentsLink: Story = {
	play: async ({ canvasElement }) => {
		await openSettingsView(canvasElement);

		await screen.findByText("Personal preferences for your chat experience.");

		const manageAgentsLink = await screen.findByRole("link", {
			name: "Manage agents",
		});
		await userEvent.click(manageAgentsLink);

		await screen.findByText(
			/organization model choices and deployment-wide Coder Agents capabilities/,
		);
	},
};

const debugWorkspaceBuildRouter = (buildId: string) =>
	reactRouterParameters({
		location: {
			path: "/agents",
			searchParams: { [debugWorkspaceBuildSearchParam]: buildId },
		},
		routing: [agentsRouting, aiSettingsRouting],
	});

const projectPageParameters = {
	reactRouter: reactRouterParameters({
		location: { path: `/agents/projects/${MockChatProject.id}` },
		routing: [agentsRouting, aiSettingsRouting],
	}),
	// On a phone the project page replaces the chat list.
	pixel: { matrix: { viewports: ["phone", "desktop"] } },
};

// Each play waits for its state so the Chromatic snapshot captures it.
export const ProjectLoading: Story = {
	parameters: projectPageParameters,
	beforeEach: () => {
		spyOn(API.experimental, "getChatProjects").mockReturnValue(
			new Promise(() => {}),
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByRole("status", { name: "Loading project" });
	},
};

export const ProjectLoadError: Story = {
	parameters: projectPageParameters,
	beforeEach: () => {
		spyOn(API.experimental, "getChatProjects").mockRejectedValue(
			mockApiError({ message: "Failed to list chat projects." }),
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByText("Failed to load project");
	},
};

export const ProjectLoaded: Story = {
	parameters: projectPageParameters,
	beforeEach: () => {
		spyOn(API.experimental, "getChatProjectSkills").mockResolvedValue([]);
		spyOn(API.experimental, "getChatProjectACL").mockResolvedValue(
			MockChatProjectACL,
		);
		spyOn(API.experimental, "getChatProjectInstructions").mockResolvedValue(
			MockUnsetChatProjectInstructions,
		);
		spyOn(API.experimental, "getChatProjects").mockResolvedValue([
			MockChatProject,
		]);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByRole("button", { name: "Project actions" });
	},
};

export const ProjectNotFound: Story = {
	parameters: projectPageParameters,
	beforeEach: () => {
		spyOn(API.experimental, "getChatProjects").mockResolvedValue([]);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await canvas.findByText("Project not found");
	},
};

export const ProjectsList: Story = {
	parameters: {
		...projectPageParameters,
		reactRouter: reactRouterParameters({
			location: { path: "/agents/projects" },
			routing: [agentsRouting, aiSettingsRouting],
		}),
		queries: [
			{ key: chatProjectsKey, data: [MockChatProject] },
			{ key: chatProjectSummariesKey, data: [MockChatProjectSummary] },
		],
	},
};

export const ShortMobileProjectsList: Story = {
	...ProjectsList,
	decorators: ShortMobileViewport.decorators,
	parameters: {
		...ProjectsList.parameters,
		...ShortMobileViewport.parameters,
	},
};

export const PromptLink: Story = {
	parameters: {
		reactRouter: reactRouterParameters({
			location: {
				path: "/agents",
				searchParams: {
					prompt: "Fix the flaky test in site/src/api\nand explain the cause.",
				},
			},
			routing: [agentsRouting, aiSettingsRouting],
		}),
	},
};

export const PromptLinkEdited: Story = {
	parameters: PromptLink.parameters,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("textbox", { name: "Chat message" }),
		);
		await userEvent.keyboard(" Keep it short.");
	},
};

export const DebugWorkspaceBuildLoading: Story = {
	parameters: {
		experiments: ["enable-ai-workspace-debug"],
		reactRouter: debugWorkspaceBuildRouter(MockFailedWorkspaceBuild().id),
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaceBuild").mockReturnValue(new Promise(() => {}));
	},
};

export const DebugWorkspaceBuildLoadError: Story = {
	parameters: {
		experiments: ["enable-ai-workspace-debug"],
		reactRouter: debugWorkspaceBuildRouter(MockFailedWorkspaceBuild().id),
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaceBuild").mockRejectedValue(
			mockApiError({
				message:
					"Resource not found or you do not have access to this resource",
			}),
		);
	},
};
