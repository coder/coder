import { RestrictToVerticalAxis } from "@dnd-kit/abstract/modifiers";
import { Accessibility } from "@dnd-kit/dom";
import {
	DragDropProvider,
	type DragEndEvent,
	DragOverlay,
} from "@dnd-kit/react";
import { isSortable } from "@dnd-kit/react/sortable";
import { cn } from "cn";
import {
	FoldersIcon,
	RotateCwFadingClockIcon,
	SearchIcon,
	SettingsIcon,
	SquarePenIcon,
} from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	Link,
	type Location,
	NavLink,
	useLocation,
	useMatch,
	useNavigate,
} from "react-router";
import { getErrorMessage } from "#/api/errors";
import type { ChatProjectWithSummary } from "#/api/queries/chatProjects";
import { cachedChat, reorderPinnedChat } from "#/api/queries/chats";
import type { Chat, ChatModel, Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { ProductLogo } from "#/components/Icons/ProductLogo";
import { Kbd, KbdGroup } from "#/components/Kbd/Kbd";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { mobileViewportMediaQuery } from "#/utils/mobile";
import { getOSKey, isMac } from "#/utils/platform";
import {
	AGENT_CHAT_STATUS_GROUP_ORDER,
	AGENT_CHAT_STATUS_ORDER,
	type AgentSidebarFilters,
	DEFAULT_AGENT_SIDEBAR_FILTERS,
	getSidebarChatListInput,
} from "../../../utils/agentSidebarFilters";
import { focusFirstVisible } from "../../../utils/focus";
import { buildNewChatSearch } from "../../../utils/navigation";
import { getOwnPinnedChats, isOwnPinnedChat } from "../../../utils/pinnedChats";
import {
	clickableHandleDragSensors,
	refocusKeyboardSortableDrag,
} from "../../../utils/sortableDrag";
import { getTimeGroup, TIME_GROUPS } from "../../../utils/timeGroups";
import { canManageChat } from "../../ChatActionsMenuItems";
import { MobileChatListScrollArea } from "../../MobileChatListScrollArea";
import { useMoveChatToProject } from "../../MoveToProjectMenuItems";
import { NewChatFab } from "../../NewChatFab";
import { FilterPopover } from "../filters/FilterPopover";
import { LeftSidebarToggle } from "../LeftSidebarToggle";
import { normalizeLocationSearch } from "../locationSearch";
import { SettingsNavItem } from "../settings/SettingsNavItem";
import {
	ChatTreeContext,
	type ChatTreeContextValue,
} from "../tree/ChatTreeContext";
import { ChatTreeNode } from "../tree/ChatTreeNode";
import {
	buildChatTree,
	type ChatTree,
	collectVisibleChatIDs,
} from "../tree/chatTree";
import {
	ChatDragPreview,
	DraggableChatTreeNode,
} from "../tree/DraggableChatTreeNode";
import { getChatStatusDisplay } from "../tree/statusConfig";
import { ChatDragAnnouncer } from "./ChatDragAnnouncer";
import { ChatDropArea } from "./ChatDropArea";
import {
	ChatSectionHeader,
	getSectionToggleTestId,
	PINNED_SECTION_KEY,
} from "./ChatSectionHeader";
import { LoadMoreSentinel } from "./LoadMoreSentinel";
import { PinnedSection } from "./PinnedSection";
import { type ProjectAction, projectLabelOf } from "./ProjectFolders";
import {
	applyLocalPinOrder,
	movedChatOf,
	moveKeyboardChatDrag,
	movePinnedId,
	pinnedProjectOf,
	projectIdForDrop,
	SyncDragTargetOnScroll,
} from "./projectDrag";
import { getOrganizationLabels, groupChatsByProject } from "./projectGrouping";
import { SectionSwitcher } from "./SectionSwitcher";
import { SidebarSectionHeader } from "./SidebarSectionHeader";
import { UserSidebarFooter } from "./UserSidebarFooter";

const SHARED_WITH_YOU_SECTION_KEY = "Shared with you";

type ChatHeaderActionsProps = {
	readonly filters: AgentSidebarFilters;
	readonly onFiltersChange: (filters: AgentSidebarFilters) => void;
	readonly onOpenSearchDialog?: () => void;
	readonly triggerRef: (element: HTMLButtonElement | null) => void;
};

const ChatHeaderActions: React.FC<ChatHeaderActionsProps> = ({
	filters,
	onFiltersChange,
	onOpenSearchDialog,
	triggerRef,
}) => (
	<>
		{onOpenSearchDialog && (
			<Button
				variant="subtle"
				size="icon"
				aria-label="Search chats"
				onClick={onOpenSearchDialog}
				className="size-7 sm:hidden [&>svg]:size-4 [&>svg]:p-0"
			>
				<SearchIcon />
			</Button>
		)}
		<FilterPopover
			filters={filters}
			onFiltersChange={onFiltersChange}
			triggerRef={triggerRef}
		/>
	</>
);

type ChatsHeaderProps = ChatHeaderActionsProps & {
	readonly title: string;
};

const MobileChatsHeader: React.FC<ChatsHeaderProps> = ({
	title,
	...actionsProps
}) => (
	<div className="mx-2 mb-1.5 ml-[18px] mt-3 flex h-7 shrink-0 items-center justify-between sm:hidden">
		<h2 className="m-0 text-sm font-normal leading-6 text-content-secondary">
			{title}
		</h2>
		<div className="flex items-center gap-3 [&_svg]:size-4 [&_svg]:p-0">
			<ChatHeaderActions {...actionsProps} />
		</div>
	</div>
);

const DesktopChatsHeader: React.FC<ChatsHeaderProps> = ({
	title,
	...actionsProps
}) => {
	const isMobileViewport = useMediaQuery(mobileViewportMediaQuery);
	if (isMobileViewport) {
		return null;
	}
	return (
		<SidebarSectionHeader
			title={title}
			actions={<ChatHeaderActions {...actionsProps} />}
		/>
	);
};

export type NewChatActions = {
	/** Runs inside the tap, before navigation. */
	readonly onPointerActivation: () => void;
	readonly onStart: () => void;
};

type ChatListScrollAreaProps = {
	readonly isChatsActive: boolean;
	/** Stays above the scrolling list on mobile. */
	readonly mobileHeader: React.ReactNode;
	readonly isCreating: boolean;
	readonly onBeforeNewAgent?: () => void;
	readonly newChatActions?: NewChatActions;
	readonly locationSearch: string;
	readonly children: React.ReactNode;
};

/** Scrolls the chat list, with a sticky header and New button on mobile. */
const ChatListScrollArea: React.FC<ChatListScrollAreaProps> = ({
	isChatsActive,
	mobileHeader,
	isCreating,
	onBeforeNewAgent,
	newChatActions,
	locationSearch,
	children,
}) => {
	const navigate = useNavigate();
	const isMobileViewport = useMediaQuery(mobileViewportMediaQuery);
	const isMobileChatList = isChatsActive && isMobileViewport;
	const handleNewChat = () => {
		onBeforeNewAgent?.();
		if (newChatActions) {
			newChatActions.onStart();
			return;
		}
		void navigate({
			pathname: "/agents",
			search: buildNewChatSearch(locationSearch),
		});
	};

	return (
		<>
			{isMobileChatList && mobileHeader}
			<MobileChatListScrollArea
				active={isMobileChatList}
				viewportClassName={cn(
					"sm:mask-none sm:[-webkit-mask-image:none] sm:px-0 sm:pb-0",
					isChatsActive ? "px-2 pb-16" : "px-2 pb-3",
				)}
				overlay={
					isChatsActive && (
						<NewChatFab
							disabled={isCreating}
							onPointerActivation={newChatActions?.onPointerActivation}
							onClick={handleNewChat}
						/>
					)
				}
			>
				{children}
			</MobileChatListScrollArea>
		</>
	);
};

type ChatsPanelProps = {
	readonly chatProjectsEnabled: boolean;
	/** The user's pinned projects, in pin order. */
	readonly pinnedProjects: readonly ChatProjectWithSummary[];
	/** Every project's summary, pinned or not. */
	readonly projectSummaries: readonly ChatProjectWithSummary[];
	readonly organizations: readonly Organization[];
	readonly isPinnedProjectsLoading: boolean;
	readonly pinnedProjectsError: unknown;
	readonly onRetryPinnedProjects: () => void;
	readonly onEditProject: ProjectAction;
	readonly onDeleteProject: ProjectAction;
	readonly chats: readonly Chat[];
	readonly chatErrorReasons: Record<string, string>;
	readonly modelConfigs: readonly ChatModel[];
	readonly isLoadingModelConfigs: boolean;
	readonly onArchiveSuccess?: (chatId: string) => void;
	readonly navigateAfterArchive: (chatId: string) => void;
	readonly onBeforeNewAgent?: () => void;
	readonly newChatActions?: NewChatActions;
	readonly onOpenSearchDialog?: () => void;
	readonly onOpenRenameDialog?: (chat: Chat) => void;
	readonly isCreating: boolean;
	readonly isLoading: boolean;
	readonly loadError?: unknown;
	readonly onRetryLoad?: () => void;
	readonly hasNextPage?: boolean;
	readonly onLoadMore?: () => void;
	readonly isFetchingNextPage?: boolean;
	readonly sidebarFilters: AgentSidebarFilters;
	readonly onSidebarFiltersChange: (filters: AgentSidebarFilters) => void;
	readonly onCollapse?: () => void;
	readonly activeChatId: string | undefined;
	readonly viewedProjectId: string | undefined;
	readonly isSettingsPanel: boolean;
	readonly isChatsActive: boolean;
	readonly isProjectsActive: boolean;
	readonly location: Location;
	readonly currentUserId: string;
};

export const ChatsPanel: React.FC<ChatsPanelProps> = ({
	chatProjectsEnabled,
	pinnedProjects,
	projectSummaries,
	organizations,
	isPinnedProjectsLoading,
	pinnedProjectsError,
	onRetryPinnedProjects,
	onEditProject,
	onDeleteProject,
	chats,
	chatErrorReasons,
	modelConfigs,
	isLoadingModelConfigs,
	onArchiveSuccess,
	navigateAfterArchive,
	onBeforeNewAgent,
	newChatActions,
	onOpenSearchDialog,
	onOpenRenameDialog,
	isCreating,
	isLoading,
	loadError,
	onRetryLoad,
	hasNextPage,
	onLoadMore,
	isFetchingNextPage,
	sidebarFilters,
	onSidebarFiltersChange,
	onCollapse,
	activeChatId,
	viewedProjectId,
	isSettingsPanel,
	isChatsActive,
	isProjectsActive,
	location,
	currentUserId,
}) => {
	const locationSearch = normalizeLocationSearch(location.search);
	const [expandedById, setExpandedById] = useState<Record<string, boolean>>({});
	const [collapsedSections, setCollapsedSections] = useState<
		Record<string, boolean>
	>({});
	// Explicit folder toggles. Folders without an entry follow the active
	// project, so navigation opens the right folder in the same render.
	const [projectFolderOverrides, setProjectFolderOverrides] = useState<
		Record<string, boolean>
	>({});

	const chatTree = buildChatTree(chats);
	const chatById = chatTree.chatById;
	const visibleChatIDs = collectVisibleChatIDs({
		chats,
		search: "",
		tree: chatTree,
	});
	const visibleRootIDs = chatTree.rootIds.filter((chatID) =>
		visibleChatIDs.has(chatID),
	);

	const visibleRootChats = visibleRootIDs
		.map((id) => chatById.get(id))
		.filter((chat): chat is Chat => chat !== undefined);
	const pinnedChats = getOwnPinnedChats(visibleRootChats, currentUserId);
	// Each chat outside Pinned shows once: in its pinned project's folder,
	// or else in Chats or Shared with you.
	const unpinnedChats = visibleRootChats.filter(
		(chat) => !isOwnPinnedChat(chat, currentUserId),
	);
	const { chatsByProjectId, unfiledChats, folderProjectIds } =
		groupChatsByProject(
			unpinnedChats,
			projectSummaries,
			currentUserId,
			isPinnedProjectsLoading,
		);
	const unfiledOwnedChats = unfiledChats.filter((chat) =>
		canManageChat(chat, currentUserId),
	);
	const sharedWithYouChats = unfiledChats.filter(
		(chat) => !canManageChat(chat, currentUserId),
	);
	const { chatsByProjectId: pinnedChatsByProjectId } = groupChatsByProject(
		pinnedChats,
		projectSummaries,
		currentUserId,
	);
	const hasAppliedResultFilters =
		sidebarFilters.prStatuses.length > 0 ||
		sidebarFilters.chatStatuses.length !== AGENT_CHAT_STATUS_ORDER.length ||
		sidebarFilters.unread ||
		sidebarFilters.sources.length !==
			DEFAULT_AGENT_SIDEBAR_FILTERS.sources.length ||
		sidebarFilters.sources.some(
			(source) => !DEFAULT_AGENT_SIDEBAR_FILTERS.sources.includes(source),
		);
	const disablePinnedReordering = hasAppliedResultFilters;

	// Local override for pinned order during drag. Applied
	// synchronously so there's no flash between the dnd-kit
	// transform clearing and the server data arriving.
	const [localPinOrder, setLocalPinOrder] = useState<string[] | null>(null);
	const queryClient = useQueryClient();
	const reorderMutation = useMutation({
		...reorderPinnedChat(queryClient),
		onError: (error) => {
			toast.error(getErrorMessage(error, "Failed to reorder pinned agents."));
		},
	});

	// Clear the local override when fresh data arrives from
	// the server (the mutation's onSettled invalidates queries).
	const chatsRef = useRef(chats);
	useEffect(() => {
		if (chats !== chatsRef.current) {
			chatsRef.current = chats;
			setLocalPinOrder(null);
		}
	}, [chats]);

	const sortedPinnedChats = applyLocalPinOrder(
		pinnedChats,
		localPinOrder,
		(chat) => chat.id,
	);
	const pinnedChatIds = sortedPinnedChats.map((chat) => chat.id);
	const projects = projectSummaries.map((summary) => summary.project);
	const organizationLabels = getOrganizationLabels(projects, organizations);
	const projectLabelById = new Map(
		projects.map((p) => [
			p.id,
			projectLabelOf(p, organizationLabels.get(p.id)),
		]),
	);

	const projectsNavItemRef = useRef<HTMLElement | null>(null);
	const filterTriggerRef = useRef<HTMLButtonElement | null>(null);
	const dragInstructionsId = useId();
	const moveMutation = useMoveChatToProject();

	const movePinnedChat = (chatId: string, to: number) => {
		const order = movePinnedId(pinnedChatIds, chatId, to);
		if (order) {
			setLocalPinOrder(order);
			reorderMutation.mutate({ chatId, pinOrder: to + 1 });
		}
	};

	const handleDragEnd = (event: DragEndEvent) => {
		const { source, target } = event.operation;
		if (event.canceled) {
			return;
		}
		const chat = movedChatOf(source);
		if (chat) {
			const projectId = projectIdForDrop(chat, target);
			if (projectId === undefined) {
				return;
			}
			if (projectId) {
				// Open the folder so the user sees the chat arrive.
				setProjectFolderOverrides((prev) => ({ ...prev, [projectId]: true }));
			}
			moveMutation.mutate({ chatId: chat.id, projectId });
			return;
		}

		// dnd-kit has already moved the dragged pin to source.index, so the drop
		// target does not matter. The pins can change during a drag, so the old
		// index comes from the chat ID.
		if (
			disablePinnedReordering ||
			!isSortable(source) ||
			pinnedProjectOf(source)
		) {
			return;
		}
		movePinnedChat(String(source.id), source.index);
	};

	// Auto-expand ancestors of the active chat so it's always visible.
	// Only runs when activeChatId changes, not on every parentById
	// recalculation, so user-initiated collapse is preserved.
	const parentByIdRef = useRef<ChatTree["parentById"]>(chatTree.parentById);
	useEffect(() => {
		parentByIdRef.current = chatTree.parentById;
	});
	useEffect(() => {
		if (!activeChatId) {
			return;
		}
		const parentById = parentByIdRef.current;
		const toExpand: string[] = [];
		let cursor = parentById.get(activeChatId);
		const seen = new Set<string>();
		while (cursor && !seen.has(cursor)) {
			seen.add(cursor);
			toExpand.push(cursor);
			cursor = parentById.get(cursor);
		}
		if (toExpand.length > 0) {
			setExpandedById((prev) => {
				if (toExpand.every((id) => prev[id])) {
					return prev;
				}
				const next = { ...prev };
				for (const id of toExpand) {
					next[id] = true;
				}
				return next;
			});
		}
	}, [activeChatId]);

	// The sidebar's list leaves out the user's own project chats, and the chat
	// page loads the active chat, so its cached entity names the project.
	const { data: activeChatEntity } = useQuery(cachedChat(activeChatId));
	// Folders default open for the active chat's project or the project page.
	const activeProjectId =
		(activeChatId
			? (chatById.get(activeChatId) ?? activeChatEntity)?.project_id
			: undefined) ?? viewedProjectId;
	const [seenActiveProjectId, setSeenActiveProjectId] =
		useState(activeProjectId);
	if (activeProjectId !== seenActiveProjectId) {
		// Arriving at a project clears an earlier collapse. A collapse made while
		// there remains until the next arrival. The folder being left keeps its
		// state, so navigating never collapses a folder.
		setSeenActiveProjectId(activeProjectId);
		const keepsLeftFolderOpen =
			seenActiveProjectId !== undefined &&
			!(seenActiveProjectId in projectFolderOverrides);
		const clearsArrivalOverride =
			activeProjectId !== undefined &&
			activeProjectId in projectFolderOverrides;
		if (keepsLeftFolderOpen || clearsArrivalOverride) {
			setProjectFolderOverrides((prev) => {
				const next = { ...prev };
				if (
					seenActiveProjectId !== undefined &&
					!(seenActiveProjectId in prev)
				) {
					next[seenActiveProjectId] = true;
				}
				if (activeProjectId !== undefined) {
					delete next[activeProjectId];
				}
				return next;
			});
		}
	}
	const toggleProject = (projectId: string) => {
		setProjectFolderOverrides((prev) => ({
			...prev,
			[projectId]: !(prev[projectId] ?? projectId === activeProjectId),
		}));
	};

	const toggleExpanded = (chatID: string) => {
		setExpandedById((prev) => ({ ...prev, [chatID]: !prev[chatID] }));
	};
	const toggleSection = (sectionKey: string) => {
		setCollapsedSections((prev) => ({
			...prev,
			[sectionKey]: !prev[sectionKey],
		}));
	};
	const expandSection = (sectionKey: string) => {
		setCollapsedSections((prev) => ({ ...prev, [sectionKey]: false }));
	};

	const chatTreeCtx: ChatTreeContextValue = {
		chatTree,
		chatById,
		visibleChatIDs,
		normalizedSearch: "",
		expandedById,
		modelConfigs,
		isLoadingModelConfigs,
		chatErrorReasons,
		activeChatId,
		currentUserId,
		toggleExpanded,
		onArchiveSuccess,
		navigateAfterArchive,
		onOpenRenameDialog,
		dragInstructionsId,
		projectLabelById,
	};

	const chatSections = (
		sidebarFilters.groupBy === "chat_status"
			? AGENT_CHAT_STATUS_GROUP_ORDER.map((status) => {
					const label = getChatStatusDisplay(status).label;
					return {
						key: label,
						label,
						chats: unfiledOwnedChats.filter((chat) => chat.status === status),
					};
				})
			: TIME_GROUPS.map((group) => ({
					key: group,
					label: group,
					chats: unfiledOwnedChats.filter(
						(chat) => getTimeGroup(chat.updated_at) === group,
					),
				}))
	).filter((section) => section.chats.length > 0);
	// Project chats live only in their folders, so a Chats section whose
	// chats are all filed is empty. While projects load, chats with a project
	// are held back, so the section is not known to be empty yet.
	const isWithholdingProjectChats =
		isPinnedProjectsLoading && unpinnedChats.some((chat) => chat.project_id);
	const isShowingEmptyState =
		!isWithholdingProjectChats &&
		pinnedChats.length === 0 &&
		sharedWithYouChats.length === 0 &&
		chatSections.length === 0;
	const isShowingPinnedSection =
		pinnedChats.length > 0 ||
		(chatProjectsEnabled &&
			(pinnedProjects.length > 0 ||
				isPinnedProjectsLoading ||
				Boolean(pinnedProjectsError)));
	const isViewingArchived = sidebarFilters.archiveStatus === "archived";
	const chatsHeadingLabel = isViewingArchived ? "Archived chats" : "Chats";
	const emptyStateMessage = hasAppliedResultFilters
		? "No chats match these filters"
		: isViewingArchived
			? "No archived chats"
			: "No chats yet";
	const chatsHeaderProps: ChatsHeaderProps = {
		title: chatsHeadingLabel,
		filters: sidebarFilters,
		onFiltersChange: onSidebarFiltersChange,
		onOpenSearchDialog,
		triggerRef: (element) => {
			filterTriggerRef.current = element;
		},
	};
	const chatsHeader = <DesktopChatsHeader {...chatsHeaderProps} />;

	const clearResultFilters = () => {
		onSidebarFiltersChange({
			...sidebarFilters,
			prStatuses: [],
			chatStatuses: AGENT_CHAT_STATUS_ORDER,
			unread: false,
			sources: DEFAULT_AGENT_SIDEBAR_FILTERS.sources,
		});
	};

	// The Projects nav item hides on a small screen, where the chat filters
	// take focus instead.
	const focusSidebarFallback = () =>
		focusFirstVisible([projectsNavItemRef.current, filterTriggerRef.current]);

	return (
		<div
			className={cn(
				"absolute inset-0 flex flex-col sm:transition-transform sm:duration-200 sm:ease-in-out",
				isSettingsPanel && "-translate-x-full",
			)}
			aria-hidden={isSettingsPanel}
			inert={isSettingsPanel ? true : undefined}
		>
			<nav
				aria-label="Sidebar"
				className="hidden px-2 pt-1 pb-1.5 sm:flex sm:flex-col sm:gap-0.5"
			>
				<div className="flex items-center justify-between mb-2 ml-2.5">
					<div className="flex items-center gap-2">
						<NavLink to="/workspaces" className="inline-flex">
							<ProductLogo className="size-6" />
						</NavLink>
						<SectionSwitcher />
					</div>
					<div className="flex items-center gap-1">
						<Tooltip>
							<TooltipTrigger asChild>
								<Button
									asChild
									variant="subtle"
									size="icon"
									aria-label="Settings"
									className={cn(
										"size-7 min-w-0 text-content-secondary hover:text-content-primary",
										isSettingsPanel && "text-content-primary",
									)}
								>
									<Link
										to="/agents/settings"
										state={{ from: location.pathname + locationSearch }}
									>
										<SettingsIcon />
									</Link>
								</Button>
							</TooltipTrigger>
							<TooltipContent side="bottom" className="flex items-center gap-2">
								Settings
								<KbdGroup>
									<Kbd>{getOSKey()}</Kbd>
									<Kbd>,</Kbd>
								</KbdGroup>
							</TooltipContent>
						</Tooltip>
						{onCollapse && <LeftSidebarToggle isOpen onToggle={onCollapse} />}
					</div>
				</div>
				<SettingsNavItem
					icon={SquarePenIcon}
					label="New chat"
					active={isChatsActive}
					to={{ pathname: "/agents", search: locationSearch }}
					onClick={onBeforeNewAgent}
					disabled={isCreating}
				/>
				{chatProjectsEnabled && (
					<SettingsNavItem
						icon={FoldersIcon}
						label="Projects"
						active={isProjectsActive}
						ref={(element) => {
							projectsNavItemRef.current = element;
						}}
						to={{ pathname: "/agents/projects", search: locationSearch }}
					/>
				)}
				<AutomationsNavItem />
				{onOpenSearchDialog && (
					<SettingsNavItem
						icon={SearchIcon}
						label="Search"
						active={false}
						ariaLabel="Search chats"
						ariaKeyShortcuts={isMac() ? "Meta+K" : "Control+K"}
						onClick={onOpenSearchDialog}
						className="group focus-visible:bg-surface-tertiary/50 focus-visible:text-content-primary"
						trailing={
							<KbdGroup className="opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100">
								<Kbd>{getOSKey()}</Kbd>
								<Kbd>K</Kbd>
							</KbdGroup>
						}
					/>
				)}
			</nav>
			<div className="relative min-h-0 flex-1 flex flex-col">
				{!chatProjectsEnabled && chatsHeader}
				<ChatListScrollArea
					isChatsActive={isChatsActive}
					isCreating={isCreating}
					onBeforeNewAgent={onBeforeNewAgent}
					newChatActions={newChatActions}
					locationSearch={locationSearch}
					mobileHeader={<MobileChatsHeader {...chatsHeaderProps} />}
				>
					<DragDropProvider
						// The chat link is the drag handle, so a click and Enter must
						// still open the chat.
						sensors={clickableHandleDragSensors}
						// The Accessibility plugin gives each drag handle role="button",
						// aria-pressed, and aria-disabled, which would turn the chat links
						// into buttons, so the panel announces drags itself.
						plugins={(defaults) => [
							...defaults.filter((plugin) => plugin !== Accessibility),
							SyncDragTargetOnScroll,
						]}
						modifiers={[RestrictToVerticalAxis]}
						onDragOver={(_event, manager) =>
							refocusKeyboardSortableDrag(manager)
						}
						onDragMove={moveKeyboardChatDrag}
						onDragEnd={handleDragEnd}
					>
						<ChatDropArea target={{ kind: "unfiled", folderProjectIds }}>
							{chatProjectsEnabled && (
								<div className="group-data-[drop=unavailable]/drop:opacity-50">
									{chatsHeader}
								</div>
							)}
							<div className="flex flex-col gap-2 sm:px-2 sm:pb-3">
								{loadError ? (
									<div className="space-y-3 px-1">
										<ErrorAlert error={loadError} />
										{onRetryLoad && (
											<Button size="sm" variant="outline" onClick={onRetryLoad}>
												Retry
											</Button>
										)}
									</div>
								) : isLoading ? (
									<>
										<Skeleton className="ml-2.5 h-3.5 w-16" />
										<div className="flex flex-col gap-0.5">
											{Array.from({ length: 6 }, (_, i) => (
												<div
													key={i}
													className="flex items-start gap-2 rounded-md px-2 py-1"
												>
													<Skeleton className="mt-0.5 size-5 shrink-0 rounded-md" />
													<div className="min-w-0 flex-1 space-y-1.5">
														<Skeleton
															className="h-3.5"
															style={{ width: `${55 + ((i * 17) % 35)}%` }}
														/>
														<Skeleton className="h-3 w-20" />
													</div>
												</div>
											))}
										</div>
									</>
								) : (
									<ChatTreeContext value={chatTreeCtx}>
										<div className="pb-2">
											{isShowingPinnedSection && (
												<PinnedSection
													pinnedChats={sortedPinnedChats}
													canReorderChats={!disablePinnedReordering}
													onMovePinnedChat={movePinnedChat}
													expanded={!collapsedSections[PINNED_SECTION_KEY]}
													onToggle={() => toggleSection(PINNED_SECTION_KEY)}
													onExpand={() => expandSection(PINNED_SECTION_KEY)}
													focusFallback={focusSidebarFallback}
													projectFolders={
														chatProjectsEnabled
															? {
																	pinnedProjects,
																	dragInstructionsId,
																	organizations,
																	chatsByProjectId,
																	pinnedChatsByProjectId,
																	chatListInput:
																		getSidebarChatListInput(sidebarFilters),
																	showUnreadCounts:
																		!isViewingArchived &&
																		!hasAppliedResultFilters,
																	expandedProjectIds: Object.fromEntries(
																		pinnedProjects.map(({ project }) => [
																			project.id,
																			projectFolderOverrides[project.id] ??
																				project.id === activeProjectId,
																		]),
																	),
																	onToggle: toggleProject,
																	onEdit: onEditProject,
																	onDelete: onDeleteProject,
																	isLoading: isPinnedProjectsLoading,
																	error: pinnedProjectsError,
																	onRetry: onRetryPinnedProjects,
																	emptyMessage: emptyStateMessage,
																}
															: undefined
													}
												/>
											)}
											{isShowingEmptyState ? (
												<div className="not-first:mt-3 rounded-lg border border-dashed bg-surface-primary p-4 text-center text-xs text-content-secondary">
													<p className="m-0">{emptyStateMessage}</p>
													{hasAppliedResultFilters && (
														<button
															type="button"
															className="mt-2 cursor-pointer border-none bg-transparent p-0 text-xs text-content-secondary hover:text-content-primary hover:underline"
															onClick={clearResultFilters}
														>
															Clear filters
														</button>
													)}
												</div>
											) : (
												<>
													{sharedWithYouChats.length > 0 && (
														<div className="not-first:mt-3">
															<ChatSectionHeader
																label={SHARED_WITH_YOU_SECTION_KEY}
																count={sharedWithYouChats.length}
																expanded={
																	!collapsedSections[
																		SHARED_WITH_YOU_SECTION_KEY
																	]
																}
																onToggle={() =>
																	toggleSection(SHARED_WITH_YOU_SECTION_KEY)
																}
																testId={getSectionToggleTestId(
																	SHARED_WITH_YOU_SECTION_KEY,
																)}
															/>
															{!collapsedSections[
																SHARED_WITH_YOU_SECTION_KEY
															] && (
																<div className="flex flex-col gap-0.5">
																	{sharedWithYouChats.map((chat) => (
																		<ChatTreeNode key={chat.id} chat={chat} />
																	))}
																</div>
															)}
														</div>
													)}
													{chatSections.map((section) => {
														const isSectionExpanded =
															!collapsedSections[section.key];
														return (
															<div key={section.key} className="not-first:mt-3">
																<ChatSectionHeader
																	label={section.label}
																	count={section.chats.length}
																	expanded={isSectionExpanded}
																	onToggle={() => toggleSection(section.key)}
																	testId={getSectionToggleTestId(section.key)}
																/>
																{isSectionExpanded && (
																	<div className="flex flex-col gap-0.5">
																		{section.chats.map((chat) =>
																			chatProjectsEnabled ? (
																				<DraggableChatTreeNode
																					key={chat.id}
																					chat={chat}
																				/>
																			) : (
																				<ChatTreeNode
																					key={chat.id}
																					chat={chat}
																				/>
																			),
																		)}
																	</div>
																)}
															</div>
														);
													})}
												</>
											)}
										</div>
										{(hasNextPage || isFetchingNextPage) && (
											<LoadMoreSentinel
												onLoadMore={onLoadMore}
												isFetchingNextPage={isFetchingNextPage}
											/>
										)}
									</ChatTreeContext>
								)}
							</div>
						</ChatDropArea>
						{/* dnd-kit shows the overlay in the top layer, so the ScrollArea's
						    clip and mask do not reach it. */}
						<DragOverlay disabled={(source) => !movedChatOf(source)}>
							{(source) => {
								const chat = movedChatOf(source);
								return chat && <ChatDragPreview chat={chat} />;
							}}
						</DragOverlay>
						<ChatDragAnnouncer
							instructionsId={dragInstructionsId}
							chatPinCount={pinnedChatIds.length}
							projectPinCount={pinnedProjects.length}
						/>
					</DragDropProvider>
				</ChatListScrollArea>
			</div>
			<UserSidebarFooter />
		</div>
	);
};

const AutomationsNavItem: React.FC = () => {
	const { experiments } = useDashboard();
	const location = useLocation();
	const isActive = useMatch("/agents/automations/*") !== null;

	if (!experiments.includes("chat-automations")) {
		return null;
	}

	return (
		<SettingsNavItem
			icon={RotateCwFadingClockIcon}
			label="Automations"
			active={isActive}
			to={{
				pathname: "/agents/automations",
				search: normalizeLocationSearch(location.search),
			}}
		/>
	);
};
