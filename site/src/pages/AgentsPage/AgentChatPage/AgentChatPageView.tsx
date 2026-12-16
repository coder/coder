import { cn } from "cn";
import { ArchiveIcon, TriangleAlertIcon } from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import type { UrlTransform } from "streamdown";
import type * as TypesGen from "#/api/typesGenerated";
import type { ChatMessagePart } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { useProxy } from "#/contexts/ProxyContext";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { getAgentBrowserApp } from "#/modules/apps/apps";
import { belowLgViewportMediaQuery } from "#/utils/mobile";
import { generateConnectionSessionId, generateUUID } from "#/utils/random";
import {
	AgentChatInput,
	type ChatMessageInputRef,
} from "../components/AgentChatInput";
import {
	ChatConversationSkeleton,
	ChatOverviewCardSkeleton,
	RightPanelSkeleton,
} from "../components/AgentsSkeletons";
import type { ChatDetailError } from "../components/ChatConversation/chatError";
import {
	selectChatStatus,
	useChatSelector,
	type useChatStore,
} from "../components/ChatConversation/chatStore";

import { QueuedForCapacityCallout } from "../components/ChatConversation/QueuedForCapacityCallout";
import type { EditingTarget } from "../components/ChatConversation/types";
import { DesktopPanelContext } from "../components/ChatElements/tools/DesktopPanelContext";
import { getPreviewAccess } from "../components/ChatElements/tools/OpenPreviewTool";
import { ChatOverviewCard } from "../components/ChatOverviewCard";
import { chatOverviewReserveClassName } from "../components/ChatOverviewCardShell";
import type { OverviewTarget } from "../components/ChatOverviewCardView";
import type { SendChatMessageOptions } from "../components/ChatPageContent";
import { ChatPageInput, ChatPageTimeline } from "../components/ChatPageContent";
import { ChatSummaryPanel } from "../components/ChatSummaryPanel";
import {
	SidebarTab,
	SidebarTabView,
} from "../components/ChatsSidebar/tabs/SidebarTabView";
import { ChatTopBar } from "../components/ChatTopBar";
import { GitPanel } from "../components/GitPanel/GitPanel";
import type { GitViewRequest } from "../components/GitPanel/gitViews";
import { AppPanel } from "../components/RightPanel/AppPanel";
import { DebugPanel } from "../components/RightPanel/DebugPanel/DebugPanel";
import { DesktopPanel } from "../components/RightPanel/DesktopPanel";
import {
	RightPanel,
	RightPanelToggle,
} from "../components/RightPanel/RightPanel";
import { RightPanelAddTabControl } from "../components/RightPanel/RightPanelAddTabControl";
import { UserTabPanel } from "../components/RightPanel/UserTabPanel";
import { getWorkspaceStatus, StatusIcon } from "../components/StatusIcon";
import { ChatWorkspaceContext } from "../context/ChatWorkspaceContext";
import { TerminalClientSessionContext } from "../context/TerminalClientSessionContext";
import { chatWidthClass, useChatFullWidth } from "../hooks/useChatFullWidth";
import { useChatOverview } from "../hooks/useChatOverview";
import {
	getPersistedDefaultTerminalHidden,
	getPersistedDefaultTerminalReconnectionToken,
	getPersistedRightPanelTabs,
	getPersistedVisibleSingletonTabs,
	savePersistedDefaultTerminalHidden,
	savePersistedDefaultTerminalReconnectionToken,
	savePersistedRightPanelTabs,
	savePersistedVisibleSingletonTabs,
} from "../utils/rightPanelTabStorage";
import {
	isSingletonRightPanelTabId,
	openPreviewTab,
	type PortSelection,
	type RightPanelTabState,
	type SingletonRightPanelTabId,
	singletonRightPanelTabIds,
	type UserRightPanelTab,
	validateUserRightPanelTabs,
} from "../utils/rightPanelTabs";
import {
	getPersistedSidebarTabId,
	savePersistedSidebarTabId,
} from "../utils/sidebarTabStorage";

type ChatStoreHandle = ReturnType<typeof useChatStore>["store"];

type EditingState = {
	chatInputRef: React.RefObject<ChatMessageInputRef | null>;
	editorInitialValue: string;
	initialEditorState: string | undefined;
	remountKey: number;
	editingTarget: EditingTarget | null;
	editingFileBlocks: readonly ChatMessagePart[];
	handleBeginHistoryEdit: (messageId: number) => void;
	handleCancelEdit: () => void;
	handleSendFromInput: (options: SendChatMessageOptions) => void;
	handleContentChange: (
		content: string,
		serializedEditorState: string,
		hasFileReferences: boolean,
	) => void;
};

type AgentChatPageViewProps = {
	chat: TypesGen.Chat;
	persistedError: ChatDetailError | undefined;
	workspaceAgent?: TypesGen.WorkspaceAgent;
	workspace?: TypesGen.Workspace;
	/** The chat's workspace request failed, so `workspace` stays empty. */
	isWorkspaceUnavailable?: boolean;

	// Store handle.
	store: ChatStoreHandle;

	// Editing state.
	editing: EditingState;

	// Model/input configuration.
	effectiveSelectedModel: string;
	setSelectedModel: (model: string) => void;
	modelOptions: readonly ModelSelectorOption[];
	modelCatalog: TypesGen.OrganizationChatModelsResponse | undefined;
	modelSelectorPlaceholder: string;
	modelSelectorHelp?: React.ReactNode;
	modelCatalogError?: unknown;
	unavailableModelNotice?: string;
	reasoningEffort?: string;
	onReasoningEffortChange: (value: string) => void;
	canConfigureAgentSetup: boolean;
	providerCount?: number;
	modelCount?: number;
	unsupportedProviderNames: readonly string[];
	aiGatewayDisabled?: boolean;
	hasModelOptions: boolean;
	isModelCatalogLoading: boolean;
	onPlanModeToggle: (enabled: boolean) => void;
	isInputDisabled: boolean;
	isSubmissionPending: boolean;
	isInterruptPending: boolean;
	onWorkspaceChange?: (workspaceId: string | null) => void;
	isWorkspaceLoading: boolean;

	// Right panel state (owned by the parent so loading and
	// loaded views share the same layout).
	showSidebarPanel: boolean;
	onSetShowSidebarPanel: (next: boolean) => void;

	// Sidebar content data.
	debugLoggingEnabled: boolean;
	openPreviewEnabled: boolean;
	gitWatcher: {
		repositories: ReadonlyMap<string, TypesGen.WorkspaceAgentRepoChanges>;
		everDirty: ReadonlySet<string>;
		hasReceivedChanges: boolean;

		refresh: () => boolean;
	};

	// Chat action handlers.
	handleInterrupt: () => void;
	handleDeleteQueuedMessage: (id: number) => Promise<void>;
	handlePromoteQueuedMessage: (id: number) => Promise<void>;
	handleEditQueuedMessage: (id: number) => void;
	handleEndQueuedMessageEdit: (id: number) => Promise<void>;
	queuedMessageUnderEditID: number | null;

	onImplementPlan: () => Promise<void> | void;
	onSendAskUserQuestionResponse: (message: string) => Promise<void> | void;

	// Pagination for loading older messages.
	hasMoreMessages: boolean;
	isFetchingMoreMessages: boolean;
	hasFetchMoreError: boolean;
	onFetchMoreMessages: () => void;

	urlTransform: UrlTransform;

	// MCP server state.
	mcpServers: readonly TypesGen.MCPServerConfig[];
	selectedMCPServerIds: readonly string[];
	onMCPSelectionChange: (ids: string[]) => void;

	// Desktop chat ID (optional).
	desktopChatId?: string;
};

export const AgentChatPageView: React.FC<AgentChatPageViewProps> = ({
	chat,
	persistedError,
	workspaceAgent,
	workspace,
	isWorkspaceUnavailable = false,
	store,
	editing,
	effectiveSelectedModel,
	setSelectedModel,
	modelOptions,
	modelCatalog,
	modelSelectorPlaceholder,
	modelSelectorHelp,
	modelCatalogError,
	unavailableModelNotice,
	reasoningEffort,
	onReasoningEffortChange,
	canConfigureAgentSetup,
	providerCount,
	modelCount,
	unsupportedProviderNames,
	aiGatewayDisabled,
	hasModelOptions,
	isModelCatalogLoading,
	onPlanModeToggle,
	isInputDisabled,
	isSubmissionPending,
	isInterruptPending,
	onWorkspaceChange,
	isWorkspaceLoading,
	showSidebarPanel,
	onSetShowSidebarPanel,
	debugLoggingEnabled,
	openPreviewEnabled,
	gitWatcher,
	handleInterrupt,
	handleDeleteQueuedMessage,
	handlePromoteQueuedMessage,
	handleEditQueuedMessage,
	handleEndQueuedMessageEdit,
	queuedMessageUnderEditID,
	onImplementPlan,
	onSendAskUserQuestionResponse,
	hasMoreMessages,
	isFetchingMoreMessages,
	hasFetchMoreError,
	onFetchMoreMessages,
	urlTransform,
	mcpServers,
	selectedMCPServerIds,
	onMCPSelectionChange,
	desktopChatId,
}) => {
	const { proxy } = useProxy();
	const { user: currentUser } = useAuthenticated();
	const wildcardHostname = proxy.preferredWildcardHostname;
	const agentId = chat.id;
	const organizationId = chat.organization_id;
	const isArchived = chat.archived;
	const liveChatStatus =
		useChatSelector(store, selectChatStatus) ?? chat.status;
	const {
		chatColumnRef,
		overviewCardRef,
		overviewCardId,
		overviewToggle,
		isOverviewCardShown,
		isOverviewReserveNeeded,
		closeOverviewOverlay,
	} = useChatOverview();
	// A row opens the right panel and unmounts the focused row, so the panel
	// focuses its active tab once per id, and clears it so a remount does not
	// move focus again.
	const [panelFocusRequestId, setPanelFocusRequestId] = useState<number>();
	// A Git row also opens its view in the Git panel, which stays mounted while
	// hidden. The id keeps counting, so a repeated click applies again, and the
	// applied id stops a remounted panel from showing it again.
	const [gitViewRequest, setGitViewRequest] = useState<GitViewRequest>();
	const [appliedGitViewRequestId, setAppliedGitViewRequestId] =
		useState<number>();

	const canSubmitChatTurn = !isInputDisabled && !isSubmissionPending;

	const [isRightPanelExpanded, setIsRightPanelExpanded] = useState(false);
	const panelContentRef = useRef<HTMLDivElement>(null);
	const lastPanelFocusTarget = useRef<EventTarget | null>(null);
	const panelToggleFocusHandoffRef = useRef<HTMLButtonElement>(null);
	// The turn already running when the page loaded must not anchor the
	// scroller, even if its prompt is older than the newest messages page and
	// only renders after the user pages up. Message ids are allocated from one
	// sequence, so every user row created after mount (sends, queue
	// promotions, edit re-sends) has an id above the initial maximum.
	const [initialActiveTurnMaxMessageId] = useState<number | undefined>(() =>
		chat.status === "running" || chat.status === "interrupting"
			? (store.getSnapshot().orderedMessageIDs.at(-1) ?? -1)
			: undefined,
	);
	const [dragVisualExpanded, setDragVisualExpanded] = useState<boolean | null>(
		null,
	);
	// Expansion must never outlive the panel: when narrow-viewport
	// suppression or an explicit close hides the panel, gate expansion
	// off (rather than resetting it) so it is restored with the panel.
	const panelExpanded = dragVisualExpanded ?? isRightPanelExpanded;
	const visualExpanded = showSidebarPanel && panelExpanded;

	const [
		{ sidebarTabId, userRightPanelTabs, previewReloadCounts },
		setPanelTabs,
	] = useState<RightPanelTabState>(() => ({
		sidebarTabId: getPersistedSidebarTabId(agentId),
		userRightPanelTabs: getPersistedRightPanelTabs(agentId),
		previewReloadCounts: {},
	}));
	const setUserRightPanelTabsState = (
		update: (tabs: UserRightPanelTab[]) => UserRightPanelTab[],
	) => {
		setPanelTabs((state) => ({
			...state,
			userRightPanelTabs: update(state.userRightPanelTabs),
		}));
	};
	const [defaultTerminalHidden, setDefaultTerminalHiddenState] =
		useState<boolean>(() => getPersistedDefaultTerminalHidden(agentId));
	// Falls back to the chat ID, which keeps existing sessions.
	const [
		defaultTerminalReconnectionToken,
		setDefaultTerminalReconnectionToken,
	] = useState(
		() => getPersistedDefaultTerminalReconnectionToken(agentId) ?? agentId,
	);
	const [visibleSingletonTabs, setVisibleSingletonTabsState] = useState<
		SingletonRightPanelTabId[]
	>(() => getPersistedVisibleSingletonTabs(agentId));
	const [pendingTabId, setPendingTabId] = useState<string | null>(null);
	const [autoFocusBlockedTabId, setAutoFocusBlockedTabId] = useState<string>();
	// One client session ID per page visit, shared by every terminal in this
	// chat. It regenerates when this view remounts (switching chats or
	// reloading), independent of any terminal's reconnection token.
	const [clientSessionId] = useState(generateConnectionSessionId);

	const setSidebarTabId = (tabId: string) => {
		setPanelTabs((state) => ({ ...state, sidebarTabId: tabId }));
		setAutoFocusBlockedTabId(undefined);
	};

	useEffect(() => {
		if (!isArchived && sidebarTabId) {
			savePersistedSidebarTabId(agentId, sidebarTabId);
		}
	}, [agentId, isArchived, sidebarTabId]);

	useEffect(() => {
		if (!isArchived) {
			savePersistedRightPanelTabs(agentId, userRightPanelTabs);
		}
	}, [agentId, isArchived, userRightPanelTabs]);

	useEffect(() => {
		if (!isArchived) {
			savePersistedDefaultTerminalHidden(agentId, defaultTerminalHidden);
		}
	}, [agentId, defaultTerminalHidden, isArchived]);

	useEffect(() => {
		if (!isArchived) {
			savePersistedVisibleSingletonTabs(agentId, visibleSingletonTabs);
		}
	}, [agentId, isArchived, visibleSingletonTabs]);

	// Prefer the git repository root over the agent's expanded directory
	// for VS Code folder resolution (important for monorepos).
	const preferredFolder = (() => {
		const repoRoots = Array.from(gitWatcher?.repositories.keys() ?? []).sort();
		return repoRoots[0] || workspaceAgent?.expanded_directory;
	})();

	const workspaceRoute = workspace
		? `/@${workspace.owner_name}/${workspace.name}`
		: undefined;

	const attachedWorkspace = (() => {
		if (!workspace || !workspaceRoute) return undefined;

		const { effectiveType, statusLabel } = getWorkspaceStatus(
			workspace,
			workspaceAgent,
		);
		const statusIcon = <StatusIcon type={effectiveType} />;
		return {
			id: workspace.id,
			name: workspace.name,
			route: workspaceRoute,
			statusIcon,
			statusLabel,
		};
	})();

	// The desktop panel owns the stopped and starting states, so it only
	// needs a workspace to render; the agent arrives once the build runs.
	const availableDesktopChatId = workspace ? desktopChatId : undefined;

	const availableBrowserApp = getAgentBrowserApp(workspaceAgent);

	const singletonTabSupport: Record<SingletonRightPanelTabId, boolean> = {
		browser: availableBrowserApp !== undefined,
		desktop: availableDesktopChatId !== undefined,
		debug: debugLoggingEnabled === true,
	};
	const supportedSingletonTabs = singletonRightPanelTabIds.filter(
		(tabId) => singletonTabSupport[tabId],
	);
	// A saved choice survives a panel losing support, so the tab returns
	// once the workspace, app, or debug setting is available again.
	const shownSingletonTabs = supportedSingletonTabs.filter((tabId) =>
		visibleSingletonTabs.includes(tabId),
	);
	const isSingletonTabShown = (tabId: SingletonRightPanelTabId) =>
		shownSingletonTabs.includes(tabId);

	const validatedUserRightPanelTabs = validateUserRightPanelTabs(
		userRightPanelTabs,
		{ workspace, workspaceAgent, wildcardHostname, openPreviewEnabled },
	);

	// The built-in Terminal renders like any other terminal tab.
	const builtInTerminalTab: UserRightPanelTab = {
		id: "terminal",
		kind: "terminal",
		reconnectionToken: defaultTerminalReconnectionToken,
	};

	const isBuiltInTerminalShown =
		workspace !== undefined &&
		workspaceAgent !== undefined &&
		!defaultTerminalHidden;

	const builtInTabs = isBuiltInTerminalShown ? [builtInTerminalTab] : [];

	const userTabs = nameUnlabeledTerminals([
		...builtInTabs,
		...validatedUserRightPanelTabs,
	]);

	const openPanelAndCancelPendingSelection = () => {
		onSetShowSidebarPanel(true);
		setPendingTabId(null);
	};

	const activateRightPanelTab = (tabId: string) => {
		openPanelAndCancelPendingSelection();
		setSidebarTabId(tabId);
	};

	const openOverviewTarget = (target: OverviewTarget) => {
		// With the panel already open, a card on top of the transcript stays
		// so the user can open another row.
		if (!showSidebarPanel) {
			closeOverviewOverlay();
		}
		setPanelFocusRequestId((id) => (id ?? 0) + 1);
		if (target.tabId === "git") {
			setGitViewRequest((previous) => ({
				id: (previous?.id ?? 0) + 1,
				view: target.view,
			}));
		}
		activateRightPanelTab(target.tabId);
	};

	const showSingletonTab = (tabId: SingletonRightPanelTabId) => {
		setVisibleSingletonTabsState((currentTabIds) =>
			currentTabIds.includes(tabId) ? currentTabIds : [...currentTabIds, tabId],
		);
		activateRightPanelTab(tabId);
	};

	const desktopPanelCtx = {
		desktopChatId,
		// Only offer the action when the panel can render, which keeps a tool
		// action from selecting a Desktop tab that the tab list omits.
		onOpenDesktop: availableDesktopChatId
			? () => showSingletonTab("desktop")
			: undefined,
	};

	// Ignore late readiness from a tab the user already navigated past.
	const handleTerminalTabReady = (tabId: string) => {
		if (pendingTabId !== tabId) {
			return;
		}
		setPendingTabId(null);
		setSidebarTabId(tabId);
	};

	const handleActiveTabChange = (tabId: string) => {
		setPendingTabId(null);
		setSidebarTabId(tabId);
	};

	const startPendingTab = (tabId: string) => {
		onSetShowSidebarPanel(true);
		setPendingTabId(tabId);
	};

	const createUserRightPanelTabId = (
		kind: UserRightPanelTab["kind"],
	): string => {
		return `${kind}-${generateUUID()}`;
	};

	const handleAddTerminalTab = () => {
		if (!workspace || !workspaceAgent) {
			return;
		}

		// Reopen the built-in Terminal instead of creating Terminal 2 with no Terminal 1.
		if (defaultTerminalHidden) {
			setDefaultTerminalHiddenState(false);
			startPendingTab("terminal");
			return;
		}

		const tabId = createUserRightPanelTabId("terminal");
		setUserRightPanelTabsState((currentTabs) => [
			...currentTabs,
			{
				id: tabId,
				kind: "terminal",
				reconnectionToken: generateUUID(),
			},
		]);
		startPendingTab(tabId);
	};

	const handleOpenWorkspaceAppTab = (app: TypesGen.WorkspaceApp) => {
		if (!workspaceAgent) {
			return;
		}

		const existingTab = validatedUserRightPanelTabs.find(
			(tab) =>
				tab.kind === "workspace_app" &&
				tab.agentId === workspaceAgent.id &&
				tab.appId === app.id,
		);
		if (existingTab) {
			activateRightPanelTab(existingTab.id);
			return;
		}

		const tab: UserRightPanelTab = {
			id: createUserRightPanelTabId("workspace_app"),
			kind: "workspace_app",
			label: app.display_name ?? app.slug,
			agentId: workspaceAgent.id,
			appId: app.id,
		};

		setUserRightPanelTabsState((currentTabs) => [...currentTabs, tab]);
		activateRightPanelTab(tab.id);
	};

	const handleOpenCommandAppTab = (app: TypesGen.WorkspaceApp) => {
		if (!workspace || !workspaceAgent || !app.command) {
			return;
		}

		const existingTab = validatedUserRightPanelTabs.find(
			(tab) => tab.kind === "terminal" && tab.sourceAppId === app.id,
		);
		if (existingTab) {
			activateRightPanelTab(existingTab.id);
			return;
		}

		const tab: UserRightPanelTab = {
			id: createUserRightPanelTabId("terminal"),
			kind: "terminal",
			label: app.display_name ?? app.slug,
			reconnectionToken: generateUUID(),
			initialCommand: app.command,
			sourceAppId: app.id,
		};

		setUserRightPanelTabsState((currentTabs) => [...currentTabs, tab]);
		startPendingTab(tab.id);
	};

	const handleOpenPortTab = (selection: PortSelection) => {
		if (!workspaceAgent) {
			return;
		}

		const existingTab = validatedUserRightPanelTabs.find(
			(tab) =>
				tab.kind === "port" &&
				tab.agentId === workspaceAgent.id &&
				tab.port === selection.port &&
				tab.protocol === selection.protocol,
		);
		if (existingTab) {
			activateRightPanelTab(existingTab.id);
			return;
		}

		const tab: UserRightPanelTab = {
			id: createUserRightPanelTabId("port"),
			kind: "port",
			label: selection.label,
			agentId: workspaceAgent.id,
			port: selection.port,
			protocol: selection.protocol,
		};

		setUserRightPanelTabsState((currentTabs) => [...currentTabs, tab]);
		activateRightPanelTab(tab.id);
	};

	const previewAccess = getPreviewAccess({
		enabled: openPreviewEnabled,
		workspace,
		agent: workspaceAgent,
		userId: currentUser.id,
		chatId: chat.id,
		openTab: (preview, options) => {
			const tab = { ...preview, id: createUserRightPanelTabId("preview") };
			setPanelTabs((state) => openPreviewTab(state, tab, options));
			if (options.activate) {
				openPanelAndCancelPendingSelection();
				setAutoFocusBlockedTabId(undefined);
			}
		},
		requestFocus: () => setPanelFocusRequestId((id) => (id ?? 0) + 1),
	});
	const openLivePreviews = useEffectEvent(
		(messages: readonly TypesGen.ChatMessage[]) =>
			previewAccess?.openLivePreviews?.(
				messages,
				getAutoOpenOptions(
					panelContentRef.current,
					lastPanelFocusTarget.current,
					panelExpanded,
				),
			),
	);
	useEffect(() => store.subscribeLiveMessages(openLivePreviews), [store]);

	const handleCloseTab = (
		tabId: string,
		nextActiveTabId: string | undefined,
	) => {
		setPendingTabId((currentTabId) =>
			currentTabId === tabId ? null : currentTabId,
		);

		if (tabId === "terminal") {
			setDefaultTerminalHiddenState(true);
		} else if (isSingletonRightPanelTabId(tabId)) {
			setVisibleSingletonTabsState((currentTabIds) =>
				currentTabIds.filter((id) => id !== tabId),
			);
		} else {
			setUserRightPanelTabsState((currentTabs) =>
				currentTabs.filter((tab) => tab.id !== tabId),
			);
		}

		if (nextActiveTabId) {
			setSidebarTabId(nextActiveTabId);
		}
	};

	const handleTerminalShellExit = (
		tabId: string,
		hadFocus: boolean,
		nextActiveTabId: string | undefined,
	) => {
		// The agent starts no new shell under a finished session's reconnection
		// token, so the built-in Terminal needs a new token to reopen.
		if (tabId === "terminal") {
			const reconnectionToken = generateUUID();
			setDefaultTerminalReconnectionToken(reconnectionToken);
			if (!isArchived) {
				savePersistedDefaultTerminalReconnectionToken(
					agentId,
					reconnectionToken,
				);
			}
		}

		if (hadFocus) {
			setPanelFocusRequestId((id) => (id ?? 0) + 1);
		} else if (nextActiveTabId) {
			setAutoFocusBlockedTabId(nextActiveTabId);
		}
	};

	const isOtherUserReadOnly = !isArchived && currentUser.id !== chat.owner_id;
	// A request's rollback would overwrite an edit opened during the request.
	const canBeginEdit = !isOtherUserReadOnly && !isSubmissionPending;

	return (
		<TerminalClientSessionContext value={clientSessionId}>
			<DesktopPanelContext value={desktopPanelCtx}>
				<div className="relative flex h-full min-h-0 min-w-0 flex-1 sm:[--agents-chat-panel-min-width:360px]">
					<div
						ref={chatColumnRef}
						className={cn(
							"relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden sm:min-w-(--agents-chat-panel-min-width,0px)",
							visualExpanded && "hidden",
							showSidebarPanel && "max-lg:hidden",
							isOverviewReserveNeeded && chatOverviewReserveClassName,
						)}
					>
						<div className="relative z-10 shrink-0 overflow-visible">
							<ChatTopBar
								chat={chat}
								liveChatStatus={liveChatStatus}
								panel={{
									showSidebarPanel,
									onToggleSidebar: () =>
										onSetShowSidebarPanel(!showSidebarPanel),
									toggleFocusHandoffRef: panelToggleFocusHandoffRef,
								}}
								overviewToggle={overviewToggle}
							/>
							{Boolean(modelCatalogError) && (
								<ErrorAlert error={modelCatalogError} />
							)}
							{unavailableModelNotice && (
								<div
									role="status"
									aria-label={unavailableModelNotice}
									aria-live="polite"
									className="flex shrink-0 items-center gap-2 border-b border-border-warning bg-surface-orange px-4 py-2 text-xs text-content-primary"
								>
									<TriangleAlertIcon className="size-4 shrink-0 text-border-warning" />
									{unavailableModelNotice}
								</div>
							)}
							{isArchived && (
								<div className="flex shrink-0 items-center gap-2 border-b bg-surface-secondary px-4 py-2 text-xs text-content-secondary">
									<ArchiveIcon className="size-4 shrink-0" />
									This agent has been archived and is read-only.
								</div>
							)}
							<div
								aria-hidden
								className="pointer-events-none absolute inset-x-0 top-full z-10 h-3 sm:h-6 bg-surface-primary"
								style={{
									maskImage:
										"linear-gradient(to bottom, black 0%, rgba(0,0,0,0.6) 40%, rgba(0,0,0,0.2) 70%, transparent 100%)",
									WebkitMaskImage:
										"linear-gradient(to bottom, black 0%, rgba(0,0,0,0.6) 40%, rgba(0,0,0,0.2) 70%, transparent 100%)",
								}}
							/>
							{isOverviewCardShown && (
								<ChatOverviewCard
									ref={overviewCardRef}
									id={overviewCardId}
									chat={chat}
									store={store}
									workspace={workspace}
									workspaceAgent={workspaceAgent}
									isWorkspaceUnavailable={isWorkspaceUnavailable}
									repositories={gitWatcher.repositories}
									hasMoreMessages={hasMoreMessages}
									onOpenTarget={openOverviewTarget}
								/>
							)}
						</div>
						<ChatWorkspaceContext
							value={{
								workspaceId: workspace?.id,
								buildId: chat.build_id,
								agentId: chat.agent_id,
								agentName: workspaceAgent?.name,
								previewAccess,
							}}
						>
							<ChatPageTimeline
								organizationId={organizationId}
								store={store}
								recordStatus={chat.status}
								chatFiles={chat.files}
								initialActiveTurnMaxMessageId={initialActiveTurnMaxMessageId}
								persistedError={persistedError}
								hasMoreMessages={hasMoreMessages}
								isFetchingMoreMessages={isFetchingMoreMessages}
								hasFetchMoreError={hasFetchMoreError}
								onFetchMoreMessages={onFetchMoreMessages}
								onEditUserMessage={
									canBeginEdit ? editing.handleBeginHistoryEdit : undefined
								}
								editingMessageId={
									editing.editingTarget?.kind === "history"
										? editing.editingTarget.id
										: null
								}
								urlTransform={urlTransform}
								mcpServers={mcpServers}
								onImplementPlan={
									canSubmitChatTurn ? onImplementPlan : undefined
								}
								onSendAskUserQuestionResponse={
									canSubmitChatTurn ? onSendAskUserQuestionResponse : undefined
								}
								footer={
									chat.queued_for_capacity ? (
										<QueuedForCapacityCallout />
									) : undefined
								}
							/>
						</ChatWorkspaceContext>
						{!isArchived && (
							<div className="-mt-0.5 shrink-0 overflow-y-auto pt-0.5 pb-3 pl-4 pr-[calc(1rem+var(--chat-overview-reserve,0px))] md:pb-0 scrollbar-gutter-stable scrollbar-thin">
								<ChatPageInput
									chat={chat}
									store={store}
									modelCatalog={modelCatalog}
									onSend={editing.handleSendFromInput}
									onDeleteQueuedMessage={handleDeleteQueuedMessage}
									onPromoteQueuedMessage={handlePromoteQueuedMessage}
									onEditQueuedMessage={
										canBeginEdit ? handleEditQueuedMessage : undefined
									}
									onEndQueuedMessageEdit={
										isOtherUserReadOnly ? undefined : handleEndQueuedMessageEdit
									}
									onInterrupt={handleInterrupt}
									isInputDisabled={isInputDisabled}
									isReadOnly={isOtherUserReadOnly}
									isSendPending={isSubmissionPending}
									isInterruptPending={isInterruptPending}
									hasModelOptions={hasModelOptions}
									canConfigureAgentSetup={canConfigureAgentSetup}
									providerCount={providerCount}
									modelCount={modelCount}
									unsupportedProviderNames={unsupportedProviderNames}
									aiGatewayDisabled={aiGatewayDisabled}
									selectedModel={effectiveSelectedModel}
									onModelChange={setSelectedModel}
									modelOptions={modelOptions}
									modelSelectorPlaceholder={modelSelectorPlaceholder}
									modelSelectorHelp={modelSelectorHelp}
									reasoningEffort={reasoningEffort}
									onReasoningEffortChange={onReasoningEffortChange}
									onPlanModeToggle={onPlanModeToggle}
									isModelCatalogLoading={isModelCatalogLoading}
									onWorkspaceChange={onWorkspaceChange}
									isWorkspaceLoading={isWorkspaceLoading}
									inputRef={editing.chatInputRef}
									initialValue={editing.editorInitialValue}
									initialEditorState={editing.initialEditorState}
									remountKey={editing.remountKey}
									onContentChange={editing.handleContentChange}
									editingTarget={editing.editingTarget}
									queuedMessageUnderEditID={queuedMessageUnderEditID}
									onCancelEdit={editing.handleCancelEdit}
									editingFileBlocks={editing.editingFileBlocks}
									mcpServers={mcpServers}
									selectedMCPServerIds={selectedMCPServerIds}
									onMCPSelectionChange={onMCPSelectionChange}
									workspace={workspace}
									workspaceAgent={workspaceAgent}
									attachedWorkspace={attachedWorkspace}
									folder={preferredFolder}
								/>
							</div>
						)}
					</div>
					<RightPanel
						contentRef={panelContentRef}
						onFocusCapture={(event) => {
							lastPanelFocusTarget.current = event.target;
						}}
						isOpen={showSidebarPanel}
						isExpanded={showSidebarPanel && isRightPanelExpanded}
						onToggleExpanded={() => setIsRightPanelExpanded((prev) => !prev)}
						onClose={() => onSetShowSidebarPanel(false)}
						onVisualExpandedChange={setDragVisualExpanded}
					>
						<SidebarTabView
							activeTabId={sidebarTabId}
							onActiveTabChange={handleActiveTabChange}
							isPanelOpen={showSidebarPanel}
							isExpanded={visualExpanded}
							onToggleExpanded={() => setIsRightPanelExpanded((prev) => !prev)}
							onClose={() => onSetShowSidebarPanel(false)}
							panelToggle={
								// The closed panel stays mounted, and the chat top bar
								// shows the toggle then.
								showSidebarPanel && (
									<RightPanelToggle
										isOpen
										onToggle={() => onSetShowSidebarPanel(false)}
										focusHandoffRef={panelToggleFocusHandoffRef}
									/>
								)
							}
							chatTitle={chat.title}
							focusRequestId={panelFocusRequestId}
							onFocusRequestApplied={(id) =>
								setPanelFocusRequestId((current) =>
									current === id ? undefined : current,
								)
							}
							addTabControl={(closeTab) => (
								<RightPanelAddTabControl
									workspace={workspace}
									agent={workspaceAgent}
									host={wildcardHostname}
									isRunning={workspace?.latest_build.status === "running"}
									supportedSingletonTabs={supportedSingletonTabs}
									visibleSingletonTabs={shownSingletonTabs}
									onToggleSingletonTab={(tabId) =>
										isSingletonTabShown(tabId)
											? closeTab(tabId)
											: showSingletonTab(tabId)
									}
									onNewTerminal={handleAddTerminalTab}
									onOpenWorkspaceApp={handleOpenWorkspaceAppTab}
									onOpenCommandApp={handleOpenCommandAppTab}
									onOpenPort={handleOpenPortTab}
								/>
							)}
						>
							<SidebarTab id="summary" label="Summary">
								<ChatSummaryPanel
									chatId={agentId}
									store={store}
									hasMoreMessages={hasMoreMessages}
								/>
							</SidebarTab>

							<SidebarTab id="git" label="Git">
								<GitPanel
									chatId={agentId}
									repositories={gitWatcher.repositories}
									everDirty={gitWatcher.everDirty}
									isGitStatusLoading={
										workspaceAgent?.status === "connected" &&
										!gitWatcher.hasReceivedChanges
									}
									onRefresh={gitWatcher.refresh}
									remoteDiffStats={chat.diff_statuses}
									primaryDiffStatus={chat.diff_status}
									chatInputRef={editing.chatInputRef}
									viewRequest={
										gitViewRequest?.id !== appliedGitViewRequestId
											? gitViewRequest
											: undefined
									}
									onViewRequestApplied={setAppliedGitViewRequestId}
								/>
							</SidebarTab>

							{isSingletonTabShown("debug") && (
								<SidebarTab
									id="debug"
									label="Debug"
									onClose={(next) => handleCloseTab("debug", next)}
								>
									<DebugPanel chatId={agentId} />
								</SidebarTab>
							)}

							{isSingletonTabShown("browser") && (
								<SidebarTab
									id="browser"
									label="Browser"
									onClose={(next) => handleCloseTab("browser", next)}
								>
									{workspace && workspaceAgent && availableBrowserApp && (
										<AppPanel
											workspace={workspace}
											app={{ ...availableBrowserApp, agent: workspaceAgent }}
										/>
									)}
								</SidebarTab>
							)}

							{isSingletonTabShown("desktop") && (
								<SidebarTab
									id="desktop"
									label="Desktop"
									onClose={(next) => handleCloseTab("desktop", next)}
								>
									{workspace && availableDesktopChatId && (
										<DesktopPanel
											chatId={availableDesktopChatId}
											workspace={workspace}
											workspaceAgent={workspaceAgent}
										/>
									)}
								</SidebarTab>
							)}

							{/* User tabs come last so they sit rightmost. */}
							{userTabs.map((tab) => (
								<SidebarTab
									key={tab.id}
									id={tab.id}
									label={tab.label}
									onClose={(next) => handleCloseTab(tab.id, next)}
								>
									<UserTabPanel
										tab={tab}
										chatId={agentId}
										workspace={workspace}
										workspaceAgent={workspaceAgent}
										wildcardHostname={wildcardHostname}
										isPending={pendingTabId === tab.id}
										previewReloadCount={previewReloadCounts[tab.id] ?? 0}
										canAutoFocus={autoFocusBlockedTabId !== tab.id}
										onTerminalReady={handleTerminalTabReady}
										onTerminalShellExit={handleTerminalShellExit}
									/>
								</SidebarTab>
							))}
						</SidebarTabView>
					</RightPanel>
				</div>
			</DesktopPanelContext>
		</TerminalClientSessionContext>
	);
};

function getAutoOpenOptions(
	panel: HTMLDivElement | null,
	lastFocusTarget: EventTarget | null,
	expanded: boolean,
) {
	if (
		!panel ||
		document.hidden ||
		expanded ||
		window.matchMedia(belowLgViewportMediaQuery).matches
	) {
		return undefined;
	}
	// The browser reports the outer iframe for focus inside a preview.
	// React also sees focus in panel menus rendered outside the panel DOM.
	const active = document.activeElement;
	const panelHasFocus = panel.contains(active) || active === lastFocusTarget;
	return { activate: !panelHasFocus };
}

type LabeledUserRightPanelTab = UserRightPanelTab & { label: string };

/**
 * Names unlabeled terminal tabs by their position among them: "Terminal",
 * "Terminal 2", and so on, so closing one renumbers the ones after it.
 * Command app terminals and every other tab kind keep their own label.
 */
const nameUnlabeledTerminals = (
	tabs: readonly UserRightPanelTab[],
): LabeledUserRightPanelTab[] => {
	let terminalNumber = 0;

	return tabs.map((tab) => {
		if (tab.label !== undefined) {
			return { ...tab, label: tab.label };
		}

		terminalNumber += 1;

		const label =
			terminalNumber === 1 ? "Terminal" : `Terminal ${terminalNumber}`;

		return { ...tab, label };
	});
};

type AgentChatPageLoadingViewProps = {
	inputRef: React.RefObject<ChatMessageInputRef | null>;
	initialValue: string;
	initialEditorState: string | undefined;
	remountKey: number;
	onContentChange: (
		content: string,
		serializedEditorState: string,
		hasFileReferences: boolean,
	) => void;
	isInputDisabled: boolean;
	effectiveSelectedModel: string;
	setSelectedModel: (model: string) => void;
	modelOptions: readonly ModelSelectorOption[];
	modelSelectorPlaceholder: string;
	hasModelOptions: boolean;
	isModelCatalogLoading: boolean;
	planModeEnabled: boolean;
	onPlanModeToggle: (enabled: boolean) => void;
	showRightPanel: boolean;
};

export const AgentChatPageLoadingView: React.FC<
	AgentChatPageLoadingViewProps
> = ({
	inputRef,
	initialValue,
	initialEditorState,
	remountKey,
	onContentChange,
	isInputDisabled,
	effectiveSelectedModel,
	setSelectedModel,
	modelOptions,
	modelSelectorPlaceholder,
	hasModelOptions,
	isModelCatalogLoading,
	planModeEnabled,
	onPlanModeToggle,
	showRightPanel,
}) => {
	const [chatFullWidth] = useChatFullWidth();
	const {
		chatColumnRef,
		overviewCardRef,
		overviewCardId,
		overviewToggle,
		isOverviewCardShown,
		isOverviewReserveNeeded,
	} = useChatOverview();
	return (
		<div className="relative flex h-full min-h-0 min-w-0 flex-1 sm:[--agents-chat-panel-min-width:360px]">
			<div
				ref={chatColumnRef}
				className={cn(
					"relative flex h-full min-h-0 min-w-0 flex-1 flex-col sm:min-w-(--agents-chat-panel-min-width,0px)",
					isOverviewReserveNeeded && chatOverviewReserveClassName,
				)}
			>
				<div className="relative z-10 shrink-0">
					<ChatTopBar
						panel={{
							showSidebarPanel: showRightPanel,
							onToggleSidebar: () => {},
						}}
						overviewToggle={overviewToggle}
					/>
					{isOverviewCardShown && (
						<ChatOverviewCardSkeleton
							ref={overviewCardRef}
							id={overviewCardId}
						/>
					)}
				</div>
				<div className="min-h-0 flex-1 overflow-y-auto pr-[var(--chat-overview-reserve,0px)] scrollbar-gutter-stable scrollbar-thin">
					<div className="px-4">
						<div
							className={cn(
								"mx-auto w-full py-6",
								chatWidthClass(chatFullWidth),
							)}
						>
							<ChatConversationSkeleton />
						</div>
					</div>
				</div>
				<div className="-mt-0.5 shrink-0 overflow-y-auto pt-0.5 pb-3 pl-4 pr-[calc(1rem+var(--chat-overview-reserve,0px))] md:pb-0 scrollbar-gutter-stable scrollbar-thin">
					<AgentChatInput
						onSend={() => {}}
						inputRef={inputRef}
						initialValue={initialValue}
						initialEditorState={initialEditorState}
						remountKey={remountKey}
						onContentChange={onContentChange}
						isDisabled={isInputDisabled}
						isLoading={false}
						selectedModel={effectiveSelectedModel}
						onModelChange={setSelectedModel}
						modelOptions={modelOptions}
						modelSelectorPlaceholder={modelSelectorPlaceholder}
						planModeEnabled={planModeEnabled}
						onPlanModeToggle={onPlanModeToggle}
						isModelCatalogLoading={isModelCatalogLoading}
						hasModelOptions={hasModelOptions}
						canConfigureAgentSetup={false}
					/>
				</div>
			</div>
			{showRightPanel && (
				<RightPanel
					isOpen
					isExpanded={false}
					onToggleExpanded={() => {}}
					onClose={() => {}}
				>
					<RightPanelSkeleton
						toggle={<RightPanelToggle isOpen onToggle={() => {}} />}
					/>
				</RightPanel>
			)}
		</div>
	);
};

export const AgentChatPageNotFoundView: React.FC = () => {
	return (
		<div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
			<ChatTopBar
				panel={{
					showSidebarPanel: false,
					onToggleSidebar: () => {},
				}}
			/>
			<div className="flex flex-1 items-center justify-center text-content-secondary">
				Chat not found
			</div>
		</div>
	);
};
