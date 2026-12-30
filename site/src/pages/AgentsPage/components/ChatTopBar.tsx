import { cn } from "cn";
import {
	ArrowLeftIcon,
	ChevronDownIcon,
	ChevronRightIcon,
	EllipsisVerticalIcon,
	GitPullRequestArrowIcon,
	ListIcon,
	Share2Icon,
	UsersIcon,
} from "lucide-react";
import { useRef, useState } from "react";
import {
	useIsMutating,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { Link, useLocation, useOutletContext } from "react-router";
import { getErrorMessage } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import {
	archiveChat,
	chatArchiveMutationKey,
	chat as chatById,
	pinChat,
	unarchiveChat,
	unpinChat,
} from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import {
	Popover,
	PopoverAnchor,
	PopoverTrigger,
} from "#/components/Popover/Popover";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { prNumber } from "../utils/pullRequest";
import { clearPersistedRightPanelState } from "../utils/rightPanelTabStorage";
import { clearPersistedSidebarTabId } from "../utils/sidebarTabStorage";
import {
	ChatActionsMenu,
	canManageChat,
	getArchiveBlockedReason,
} from "./ChatActionsMenuItems";
import { getParentChatID } from "./ChatConversation/chatHelpers";
import { ChatSharingPopoverContent } from "./ChatSharingPopover";
import { LeftSidebarToggle } from "./ChatsSidebar/LeftSidebarToggle";
import { useEmbedContext } from "./EmbedContext";
import { PrStateIcon } from "./GitPanel/GitPanel";
import { PRMenuLinks, prMenuContentClassName } from "./PRMenuLinks";
import { RightPanelToggle } from "./RightPanel/RightPanel";
import { TopBarActionButton } from "./TopBarActionButton";

type SidebarPanelState = {
	showSidebarPanel: boolean;
	onToggleSidebar: () => void;
	/** Pass the ref the open panel's toggle shares. See `RightPanelToggle`. */
	toggleFocusHandoffRef?: React.RefObject<HTMLButtonElement | null>;
};

type ChatSharingTopBarButtonProps = {
	chatId: string;
	organizationId: string;
};

/** State and wiring for the button that shows and hides the overview card. */
export type ChatOverviewToggleProps = {
	/** True while the card shows, beside the transcript or on top of it. */
	isOpen: boolean;
	/** The card's `id`, named in `aria-controls` while the card shows. */
	cardId: string;
	buttonRef: React.Ref<HTMLButtonElement>;
	onToggle: () => void;
};

type ChatTopBarProps = {
	chat?: TypesGen.Chat;
	liveChatStatus?: TypesGen.ChatStatus | null;
	panel: SidebarPanelState;
	/** Leave it out to hide the overview toggle. */
	overviewToggle?: ChatOverviewToggleProps;
};

const ChatOverviewToggle: React.FC<ChatOverviewToggleProps> = ({
	isOpen,
	cardId,
	buttonRef,
	onToggle,
}) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<TopBarActionButton
				ref={buttonRef}
				onClick={onToggle}
				aria-label="Toggle overview"
				aria-expanded={isOpen}
				aria-controls={isOpen ? cardId : undefined}
				className={cn(isOpen && "bg-surface-secondary text-content-primary")}
			>
				<ListIcon />
			</TopBarActionButton>
		</TooltipTrigger>
		<TooltipContent side="bottom">Toggle overview</TooltipContent>
	</Tooltip>
);

const useChatSharingPopover = () => {
	const [isChatSharingOpen, setIsChatSharingOpen] = useState(false);
	const [contentGeneration, setContentGeneration] = useState(0);

	const handleOpenChange = (nextOpen: boolean) => {
		if (nextOpen) {
			setContentGeneration((generation) => generation + 1);
		}

		setIsChatSharingOpen(nextOpen);
	};

	return { isChatSharingOpen, contentGeneration, handleOpenChange };
};

const ChatSharingTopBarButton: React.FC<ChatSharingTopBarButtonProps> = ({
	chatId,
	organizationId,
}) => {
	const { isChatSharingOpen, contentGeneration, handleOpenChange } =
		useChatSharingPopover();

	return (
		<Popover open={isChatSharingOpen} onOpenChange={handleOpenChange}>
			<PopoverTrigger asChild>
				<TopBarActionButton
					aria-label="Share chat"
					className="hidden sm:inline-flex"
				>
					<Share2Icon />
				</TopBarActionButton>
			</PopoverTrigger>
			<ChatSharingPopoverContent
				key={contentGeneration}
				chatId={chatId}
				organizationId={organizationId}
				open={isChatSharingOpen}
			/>
		</Popover>
	);
};

type ChatTopBarActionsMenuProps = Omit<
	React.ComponentProps<typeof ChatActionsMenu>,
	"children" | "align" | "contentClassName" | "onShareChat"
> & {
	readonly canShare: boolean;
};

/** Holds the share action on mobile, where the top bar hides its button. */
const ChatTopBarActionsMenu: React.FC<ChatTopBarActionsMenuProps> = ({
	canShare,
	...menuProps
}) => {
	const { chat } = menuProps;
	const triggerRef = useRef<HTMLButtonElement>(null);
	const { isChatSharingOpen, contentGeneration, handleOpenChange } =
		useChatSharingPopover();

	return (
		<>
			<ChatActionsMenu
				{...menuProps}
				align="start"
				contentClassName="mobile-full-width-dropdown mobile-full-width-dropdown-top **:[[role=menuitem]]:text-[13px]"
				onShareChat={canShare ? () => handleOpenChange(true) : undefined}
			>
				<Button
					ref={triggerRef}
					size="icon"
					variant="subtle"
					className="size-7 shrink-0 text-content-secondary hover:text-content-primary"
					aria-label="Open agent actions"
				>
					<EllipsisVerticalIcon className="size-4" />
				</Button>
			</ChatActionsMenu>
			{canShare && (
				<Popover open={isChatSharingOpen} onOpenChange={handleOpenChange}>
					<PopoverAnchor virtualRef={triggerRef} />
					<ChatSharingPopoverContent
						key={contentGeneration}
						chatId={chat.id}
						organizationId={chat.organization_id}
						open={isChatSharingOpen}
					/>
				</Popover>
			)}
		</>
	);
};

export const ChatTopBar: React.FC<ChatTopBarProps> = ({
	chat,
	liveChatStatus,
	panel,
	overviewToggle,
}) => {
	const { isEmbedded } = useEmbedContext();
	const { user: currentUser } = useAuthenticated();
	const location = useLocation();
	const parentChatID = getParentChatID(chat);
	const parentChatQuery = useQuery({
		...chatById(parentChatID ?? ""),
		enabled: Boolean(parentChatID),
	});
	const parentChat = parentChatQuery.data;
	const isRootChat = chat !== undefined && parentChatID === undefined;
	const chatAuthorizationChecks: TypesGen.AuthorizationRequest["checks"] = {};
	if (chat !== undefined && isRootChat) {
		chatAuthorizationChecks.canShareChat = {
			object: {
				resource_type: "chat",
				owner_id: chat.owner_id,
				organization_id: chat.organization_id,
			},
			action: "share",
		};
	}
	const chatAuthorizationQuery = useQuery({
		...checkAuthorization({ checks: chatAuthorizationChecks }),
		enabled: Object.keys(chatAuthorizationChecks).length > 0,
	});
	const {
		isSidebarCollapsed,
		onToggleSidebarCollapsed,
		clearChatErrorReason,
		navigateAfterArchive,
		onOpenRenameDialog,
		activeChatChildren,
	} = useOutletContext<AgentsPageOutletContext | undefined>() ?? {};

	const queryClient = useQueryClient();
	const mutationKey = chatArchiveMutationKey(chat?.id ?? "");
	const pinOptions = pinChat(queryClient);
	const pinMutation = useMutation({
		...pinOptions,
		onError: (error, chatId, context) => {
			pinOptions.onError(error, chatId, context);
			toast.error(getErrorMessage(error, "Failed to pin agent."));
		},
	});
	const unpinOptions = unpinChat(queryClient);
	const unpinMutation = useMutation({
		...unpinOptions,
		onError: (error, chatId, context) => {
			unpinOptions.onError(error, chatId, context);
			toast.error(getErrorMessage(error, "Failed to unpin agent."));
		},
	});

	const archiveOptions = archiveChat(queryClient);
	const archiveMutation = useMutation({
		...archiveOptions,
		mutationKey,
		onSuccess: (data, chatId) => {
			archiveOptions.onSuccess(data, chatId);
			clearPersistedSidebarTabId(chatId);
			clearPersistedRightPanelState(chatId);
			clearChatErrorReason?.(chatId);
		},
		onError: (error, chatId, context) => {
			archiveOptions.onError(error, chatId, context);
			toast.error(getErrorMessage(error, "Failed to archive agent."));
		},
	});
	const unarchiveOptions = unarchiveChat(queryClient);
	const unarchiveMutation = useMutation({
		...unarchiveOptions,
		mutationKey,
		onError: (error, chatId, context) => {
			unarchiveOptions.onError(error, chatId, context);
			toast.error(getErrorMessage(error, "Failed to unarchive agent."));
		},
	});

	const chatTitle = chat?.title;
	const isArchived = chat?.archived ?? false;
	const isSharedChat = chat?.shared;
	const canManage = chat !== undefined && canManageChat(chat, currentUser.id);
	const canShare =
		isRootChat &&
		canManage &&
		Boolean(chatAuthorizationQuery.data?.canShareChat);
	const hasWorkspace = Boolean(chat?.workspace_id);
	const isArchivingThisChat = useIsMutating({ mutationKey }) > 0;
	// The per-chat stream reports status before the chat record query refetches.
	const archiveBlockedReason = chat
		? getArchiveBlockedReason(liveChatStatus ?? chat.status, activeChatChildren)
		: undefined;
	// Suppressed when there is no chat to act on (loading and not-found views).
	const showActionsMenu =
		!isEmbedded && chat !== undefined && Boolean(chatTitle);

	// Branch rows carry a /tree URL with no number, so they stay out
	// of the PR chips.
	const prStatuses = (chat?.diff_statuses ?? []).filter(
		(status) => prNumber(status) !== undefined,
	);
	const hasMultiplePRs = prStatuses.length > 1;

	return (
		<div className="flex h-12 shrink-0 items-center gap-2 border-b px-4 py-0 sm:h-auto sm:border-b-0 sm:py-1">
			{/* Mobile back button */}
			{!isEmbedded && (
				<Button
					asChild
					variant="subtle"
					size="icon"
					className="inline-flex size-7 min-w-0 shrink-0 sm:hidden"
				>
					<Link
						to={{ pathname: "/agents", search: location.search }}
						aria-label="Back"
					>
						<ArrowLeftIcon />
					</Link>
				</Button>
			)}
			{/* Desktop expand button: visible when sidebar is manually collapsed. */}
			{isSidebarCollapsed && onToggleSidebarCollapsed && (
				<LeftSidebarToggle
					isOpen={false}
					onToggle={onToggleSidebarCollapsed}
					className="hidden sm:inline-flex"
				/>
			)}
			{/* Title area */}
			<div className="flex min-w-0 flex-1 items-center gap-1.5">
				{chatTitle && (
					<div
						role="status"
						aria-live="polite"
						className="flex min-w-0 items-center gap-1.5"
					>
						{parentChat && (
							<>
								<Button
									asChild
									size="sm"
									variant="subtle"
									className="h-auto max-w-[16rem] rounded-sm px-1 py-0.5 text-sm text-content-secondary shadow-none hover:bg-transparent hover:text-content-primary"
								>
									<Link
										to={{
											pathname: `/agents/${parentChat.id}`,
											search: location.search,
										}}
									>
										<span className="truncate">{parentChat.title}</span>
									</Link>
								</Button>
								<ChevronRightIcon className="size-3.5 shrink-0 text-content-secondary/70 -ml-0.5" />
							</>
						)}
						<h2 className="m-0 truncate text-sm text-content-primary">
							{chatTitle}
						</h2>
						{isSharedChat && (
							<UsersIcon
								className="size-3.5 shrink-0 text-content-secondary"
								aria-label="Shared chat"
							/>
						)}
					</div>
				)}
				{/* Actions menu sits inline with the title so it tracks the title's right edge. */}
				{chat && showActionsMenu && (
					<ChatTopBarActionsMenu
						key={chat.id}
						canShare={canShare}
						onArchived={navigateAfterArchive}
						chat={chat}
						canManage={canManage}
						hasWorkspace={hasWorkspace}
						isArchiving={isArchivingThisChat}
						archiveBlockedReason={archiveBlockedReason}
						onPinAgent={() => pinMutation.mutate(chat.id)}
						onUnpinAgent={() => unpinMutation.mutate(chat.id)}
						onArchiveAgent={() => {
							if (isArchived) {
								return;
							}
							archiveMutation.mutate(chat.id);
						}}
						onUnarchiveAgent={() => {
							if (!isArchived) {
								return;
							}
							unarchiveMutation.mutate(chat.id);
						}}
						onOpenRenameDialog={
							!isArchived && onOpenRenameDialog
								? () => onOpenRenameDialog(chat)
								: undefined
						}
					/>
				)}
			</div>
			{/* Hidden on desktop when the sidebar panel is open,
			   which already shows PR info. */}
			{hasMultiplePRs ? (
				<DropdownMenu>
					<DropdownMenuTrigger asChild>
						<Button
							variant="outline"
							size="xs"
							className={cn(
								"gap-1.5 py-0.5 text-xs text-content-secondary hover:text-content-primary [&>svg]:p-0",
								panel.showSidebarPanel && "lg:hidden",
							)}
						>
							<GitPullRequestArrowIcon className="size-3.5 shrink-0" />
							<span className="tabular-nums">{prStatuses.length} PRs</span>
							<ChevronDownIcon className="size-3 shrink-0 opacity-70" />
						</Button>
					</DropdownMenuTrigger>
					<DropdownMenuContent align="end" className={prMenuContentClassName}>
						<PRMenuLinks prStatuses={prStatuses} Item={DropdownMenuItem} />
					</DropdownMenuContent>
				</DropdownMenu>
			) : (
				prStatuses.length === 1 && (
					<PrLink
						status={prStatuses[0]}
						className={panel.showSidebarPanel ? "lg:hidden" : undefined}
					/>
				)
			)}
			{/* Actions area */}
			<div className="ml-auto flex items-center gap-1 sm:gap-2">
				{!isEmbedded && canShare && chat && (
					<ChatSharingTopBarButton
						chatId={chat.id}
						organizationId={chat.organization_id}
					/>
				)}
				{overviewToggle && <ChatOverviewToggle {...overviewToggle} />}
				{/* The open panel shows the toggle in its own tab bar. */}
				{!panel.showSidebarPanel && (
					<RightPanelToggle
						isOpen={false}
						onToggle={panel.onToggleSidebar}
						focusHandoffRef={panel.toggleFocusHandoffRef}
					/>
				)}
			</div>
		</div>
	);
};

type PrLinkProps = {
	status: TypesGen.ChatDiffStatus;
	className?: string;
};

const PrLink: React.FC<PrLinkProps> = ({ status, className }) => {
	const number = prNumber(status);

	return (
		<a
			href={status.url}
			target="_blank"
			rel="noreferrer"
			className={cn(
				"inline-flex shrink-0 items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs font-medium text-content-secondary no-underline transition-colors hover:bg-surface-secondary hover:text-content-primary",
				className,
			)}
		>
			<PrStateIcon
				state={status.pull_request_state}
				draft={status.pull_request_draft}
				className="size-3.5! shrink-0"
			/>
			<span className="truncate max-w-30 hidden sm:inline">
				{status.pull_request_title || (number ? `#${number}` : "PR")}
			</span>
			<span className="sm:hidden">{number ?? "PR"}</span>
		</a>
	);
};
