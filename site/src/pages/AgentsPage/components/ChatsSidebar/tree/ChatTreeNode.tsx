import { cn } from "cn";
import {
	ChevronDownIcon,
	ChevronRightIcon,
	EllipsisVerticalIcon,
	UsersIcon,
} from "lucide-react";
import { useEffect, useState } from "react";
import { useIsMutating, useMutation, useQueryClient } from "react-query";
import { NavLink, useLocation } from "react-router";
import { getErrorMessage } from "#/api/errors";
import { chatProjectSummariesKey } from "#/api/queries/chatProjects";
import {
	archiveChat,
	chatArchiveMutationKey,
	chatReadStateMutationKey,
	markChatRead,
	markChatUnread,
	pinChat,
	unarchiveChat,
	unpinChat,
} from "#/api/queries/chats";
import type { Chat } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { preventRowContextMenuProps } from "#/components/ContextMenu/ContextMenu";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import { clearPersistedRightPanelState } from "../../../utils/rightPanelTabStorage";
import { clearPersistedSidebarTabId } from "../../../utils/sidebarTabStorage";
import {
	ChatActionsMenu,
	canManageChat,
	getArchiveBlockedReason,
} from "../../ChatActionsMenuItems";
import { asNonEmptyString } from "../../ChatConversation/blockUtils";
import { ChatDiffStats } from "../../ChatDiffStats";
import { normalizeLocationSearch } from "../locationSearch";
import { useChatTree } from "./ChatTreeContext";
import { getParentChatID } from "./chatTree";
import { getModelDisplayName } from "./modelDisplayName";
import {
	PinnedChatProjectIcon,
	usePinnedChatProjectNote,
} from "./PinnedChatProjectIcon";
import { getChatDisplayConfig } from "./statusConfig";

type ChatTreeNodeProps = {
	readonly chat: Chat;
	readonly depth?: number;
	/**
	 * Drag handle props for this row's chat link. Subagent rows get none, so
	 * pressing on one does not drag its root chat.
	 */
	readonly dragHandleProps?: React.ComponentProps<"a">;
	/** When omitted, the "Move up" item is hidden. */
	readonly onMovePinUp?: () => void;
	/** When omitted, the "Move down" item is hidden. */
	readonly onMovePinDown?: () => void;
};

const CHILD_INDENT_PX = 26;
// Subagents arrive newest first, so the rows past this cap are the oldest.
const SUBAGENT_ROW_CAP = 5;

export const ChatTreeNode: React.FC<ChatTreeNodeProps> = ({
	chat,
	depth = 0,
	dragHandleProps,
	onMovePinUp,
	onMovePinDown,
}) => {
	const location = useLocation();
	const locationSearch = normalizeLocationSearch(location.search);
	const {
		chatTree,
		visibleChatIDs,
		normalizedSearch,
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
		projectLabelById,
	} = useChatTree();
	const chatID = chat.id;
	const isActiveChat = activeChatId === chatID;
	const childIDs = (chatTree.childrenById.get(chatID) ?? []).filter((childID) =>
		visibleChatIDs.has(childID),
	);
	const hasChildren = childIDs.length > 0;
	const isDelegated = Boolean(getParentChatID(chat));
	const isDelegatedExecuting = isDelegated && chat.status === "running";
	const modelName = getModelDisplayName(
		chat.last_model_config_id,
		modelConfigs,
		isLoadingModelConfigs,
	);
	const errorReason =
		chat.status === "error"
			? chatErrorReasons[chat.id] || chat.last_error?.message || undefined
			: undefined;
	const lastTurnSummary = asNonEmptyString(chat.last_turn_summary);
	const isStreaming = chat.status === "running";
	const streamingSubtitle =
		isStreaming && modelName ? `${modelName} streaming…` : undefined;
	const staleTurnSummaryReleaseMs = 10_000;
	const [streamingSummary, setStreamingSummary] = useState<string | undefined>(
		isStreaming ? lastTurnSummary : undefined,
	);
	const [suppressionExpired, setSuppressionExpired] = useState(false);
	if (isStreaming) {
		if (streamingSummary !== lastTurnSummary) {
			setStreamingSummary(lastTurnSummary);
		}
		if (suppressionExpired) {
			setSuppressionExpired(false);
		}
	} else if (
		streamingSummary !== undefined &&
		lastTurnSummary !== streamingSummary
	) {
		setStreamingSummary(undefined);
		if (suppressionExpired) {
			setSuppressionExpired(false);
		}
	}
	const isStaleTurnSummary =
		!isStreaming &&
		lastTurnSummary !== undefined &&
		!suppressionExpired &&
		streamingSummary === lastTurnSummary;
	useEffect(() => {
		if (!isStaleTurnSummary) {
			return;
		}
		const timeoutId = setTimeout(() => {
			setSuppressionExpired(true);
		}, staleTurnSummaryReleaseMs);
		return () => clearTimeout(timeoutId);
	}, [isStaleTurnSummary]);
	const displayedTurnSummary = isStaleTurnSummary ? undefined : lastTurnSummary;
	const isSharedChat = chat.shared;
	const pinnedChatProjectLabel =
		chat.pin_order > 0 && chat.project_id && canManageChat(chat, currentUserId)
			? projectLabelById.get(chat.project_id)
			: undefined;
	const projectNote =
		pinnedChatProjectLabel && `In project ${pinnedChatProjectLabel}`;
	const projectNoteLink = usePinnedChatProjectNote(
		projectNote,
		dragHandleProps?.["aria-describedby"],
	);
	const subtitle =
		errorReason || streamingSubtitle || displayedTurnSummary || modelName;
	const {
		icon: StatusIcon,
		className: statusClassName,
		label: statusLabel,
		prStatuses,
	} = getChatDisplayConfig(chat);
	const workspaceId = chat.workspace_id;
	const queryClient = useQueryClient();
	const mutationKey = chatArchiveMutationKey(chat.id);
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
	const readStateMutationKey = chatReadStateMutationKey(chat.id);
	// The project's unread count changes with the chat's read state.
	const invalidateProjectSummaries = () =>
		queryClient.invalidateQueries({ queryKey: chatProjectSummariesKey });
	const markReadOptions = markChatRead(queryClient);
	const markReadMutation = useMutation({
		...markReadOptions,
		mutationKey: readStateMutationKey,
		onSuccess: invalidateProjectSummaries,
		onError: (error, chatId, context) => {
			markReadOptions.onError(error, chatId, context);
			toast.error(getErrorMessage(error, "Failed to mark agent as read."));
		},
	});
	const markUnreadOptions = markChatUnread(queryClient);
	const markUnreadMutation = useMutation({
		...markUnreadOptions,
		mutationKey: readStateMutationKey,
		onSuccess: invalidateProjectSummaries,
		onError: (error, chatId, context) => {
			markUnreadOptions.onError(error, chatId, context);
			toast.error(getErrorMessage(error, "Failed to mark agent as unread."));
		},
	});
	const isUpdatingReadState =
		useIsMutating({ mutationKey: readStateMutationKey }) > 0;
	const archiveOptions = archiveChat(queryClient);
	const archiveMutation = useMutation({
		...archiveOptions,
		mutationKey,
		onSuccess: (data, chatId) => {
			archiveOptions.onSuccess(data, chatId);
			clearPersistedSidebarTabId(chatId);
			clearPersistedRightPanelState(chatId);
			onArchiveSuccess?.(chatId);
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
	const isArchivingThisChat = useIsMutating({ mutationKey }) > 0;
	const isExpanded = normalizedSearch ? true : (expandedById[chatID] ?? false);

	const canManage = canManageChat(chat, currentUserId);

	const sharedMenuItemProps = {
		chat,
		canManage,
		hasWorkspace: Boolean(workspaceId),
		isArchiving: isArchivingThisChat,
		isUpdatingReadState,
		archiveBlockedReason: getArchiveBlockedReason(chat.status, chat.children),
		subagentCount: childIDs.length,
		isSubagentsExpanded: isExpanded,
		onToggleSubagents: () => toggleExpanded(chatID),
		onPinAgent: () => pinMutation.mutate(chat.id),
		onUnpinAgent: () => unpinMutation.mutate(chat.id),
		onMovePinUp,
		onMovePinDown,
		// Opening a chat marks it read, so the read toggle would be undone
		// immediately for the chat the user is already viewing.
		onMarkRead: isActiveChat
			? undefined
			: () => {
					if (!isUpdatingReadState) markReadMutation.mutate(chat.id);
				},
		onMarkUnread: isActiveChat
			? undefined
			: () => {
					if (!isUpdatingReadState) markUnreadMutation.mutate(chat.id);
				},
		onArchiveAgent: () => archiveMutation.mutate(chat.id),
		onUnarchiveAgent: () => unarchiveMutation.mutate(chat.id),
		onArchived: navigateAfterArchive,
		onOpenRenameDialog: onOpenRenameDialog
			? () => onOpenRenameDialog(chat)
			: undefined,
		prStatuses: prStatuses.filter((status) => status.url),
	};

	return (
		<div className="flex min-w-0 flex-col gap-0.5">
			<ChatActionsMenu
				{...sharedMenuItemProps}
				variant="context"
				contentClassName="max-w-72 **:[[role=menuitem]]:text-[13px]"
			>
				<div
					data-testid={`agents-tree-node-${chat.id}`}
					className={cn(
						"group relative -mx-2 flex min-w-0 select-none items-start gap-1.5 rounded-none pl-3 pr-3.5 text-content-secondary",
						"transition-none [@media(hover:hover)]:hover:bg-surface-tertiary/50 [@media(hover:hover)]:hover:text-content-primary data-[state=open]:bg-surface-tertiary/50 data-[state=open]:text-content-primary has-data-[state=open]:bg-surface-tertiary/50 has-data-[state=open]:text-content-primary",
						// pl-2.75 is pl-3 minus the active border, so content does not shift.
						"has-aria-[current=page]:border-l has-aria-[current=page]:border-content-primary has-aria-[current=page]:bg-surface-quaternary/50 has-aria-[current=page]:pl-2.75 has-aria-[current=page]:text-content-primary data-[state=open]:has-aria-[current=page]:bg-surface-quaternary/50 has-data-[state=open]:has-aria-[current=page]:bg-surface-quaternary/50 [@media(hover:hover)]:has-aria-[current=page]:hover:bg-surface-quaternary/50",
					)}
				>
					<div
						className={cn(
							"group/icon relative mt-1.5 size-5 shrink-0",
							hasChildren && "cursor-pointer",
						)}
						style={
							depth > 0 ? { marginLeft: depth * CHILD_INDENT_PX } : undefined
						}
					>
						<div
							className={cn(
								"flex size-5 items-center justify-center rounded-md",
								hasChildren &&
									"[@media(hover:hover)]:group-hover/icon:invisible group-has-focus-visible/icon:invisible",
							)}
						>
							<StatusIcon
								data-testid={
									isDelegatedExecuting
										? `agents-tree-executing-${chat.id}`
										: undefined
								}
								role="img"
								aria-label={statusLabel}
								className={cn("size-3.5 shrink-0", statusClassName)}
							/>
						</div>
						{hasChildren && (
							<Button
								variant="subtle"
								size="icon"
								onClick={() => toggleExpanded(chatID)}
								className={cn(
									"absolute inset-0 flex size-5 min-w-0 items-center justify-center rounded-md p-0 text-content-secondary/60 opacity-0 pointer-events-none hover:text-content-primary [&>svg]:size-3.5",
									"[@media(hover:hover)]:group-hover/icon:opacity-100 [@media(hover:hover)]:group-hover/icon:pointer-events-auto focus-visible:opacity-100",
								)}
								data-testid={`agents-tree-toggle-${chat.id}`}
								aria-label={isExpanded ? "Collapse" : "Expand"}
								aria-expanded={isExpanded}
							>
								{isExpanded ? <ChevronDownIcon /> : <ChevronRightIcon />}
							</Button>
						)}
					</div>
					<NavLink
						{...dragHandleProps}
						{...projectNoteLink.linkProps}
						to={{
							pathname: `/agents/${chat.id}`,
							search: locationSearch,
						}}
						className="flex min-h-0 min-w-0 flex-1 items-start gap-2 rounded-[inherit] py-1 pr-0.5 text-inherit no-underline"
					>
						{({ isActive }) => (
							<div className="min-w-0 flex-1 overflow-hidden text-left">
								<div className="flex min-w-0 items-center gap-1.5 overflow-hidden">
									<span
										className={cn(
											"block flex-1 truncate text-[13px] text-content-primary",
											!isActive &&
												"opacity-85 [@media(hover:hover)]:group-hover:opacity-100 group-data-[state=open]:opacity-100 group-has-data-[state=open]:opacity-100",
										)}
									>
										{chat.title}
									</span>
									{chat.has_unread && !isActiveChat && (
										<span className="sr-only">(unread)</span>
									)}
								</div>
								<div className="flex min-w-0 items-center gap-1.5">
									<ChatDiffStats chat={chat} />
									<div
										className={cn(
											"min-w-0 overflow-hidden text-[13px] leading-4",
											errorReason
												? "line-clamp-1 whitespace-normal text-content-secondary wrap-anywhere"
												: "truncate text-content-secondary",
										)}
										title={subtitle}
									>
										{subtitle}
									</div>
								</div>
							</div>
						)}
					</NavLink>
					{projectNote && (
						<PinnedChatProjectIcon
							noteId={projectNoteLink.noteId}
							note={projectNote}
							isOpenFromLinkFocus={projectNoteLink.isNoteOpenFromFocus}
						/>
					)}
					<div className="relative my-1 flex w-3.5 shrink-0 flex-col items-end self-stretch">
						<div className="flex h-6 w-3.5 shrink-0 items-center justify-end">
							{isArchivingThisChat ? (
								<Spinner
									className="h-3.5 w-3.5 text-content-secondary"
									loading
								/>
							) : (
								chat.has_unread &&
								!isActiveChat && (
									<span
										className={cn(
											"flex w-3.5 shrink-0 justify-center",
											// The unread dot swaps out for the actions trigger on
											// hover, keyboard focus, or while a menu is open.
											"[@media(hover:hover)]:group-hover:hidden group-has-focus-visible:hidden group-data-[state=open]:hidden group-has-data-[state=open]:hidden",
										)}
									>
										<span
											className="size-2 rounded-full bg-content-link"
											data-testid={`unread-indicator-${chat.id}`}
											aria-hidden="true"
										/>
									</span>
								)
							)}
						</div>
						{isSharedChat && (
							<UsersIcon
								className="mt-auto size-3.5 text-content-secondary"
								aria-label="Shared chat"
							/>
						)}
						{!isArchivingThisChat && (
							<ChatActionsMenu
								{...sharedMenuItemProps}
								contentClassName="max-w-72 **:[[role=menuitem]]:text-[13px]"
							>
								<Button
									size="icon"
									variant="subtle"
									className={cn(
										"absolute top-0 -right-1.5 flex h-6 w-6 min-w-0 justify-end rounded-none pr-1.5 pl-0 opacity-0 text-content-secondary hover:text-content-primary [@media(hover:hover)]:group-hover:opacity-100 group-has-focus-visible:opacity-100 data-[state=open]:opacity-100 group-data-[state=open]:opacity-100",
										// Matches the unread dot's 14px slot so both share a center.
										"[&>svg]:size-3.5! [&>svg]:p-0",
										isActiveChat && "opacity-100",
									)}
									aria-label={`Open actions for ${chat.title}`}
									{...preventRowContextMenuProps}
								>
									<EllipsisVerticalIcon />
								</Button>
							</ChatActionsMenu>
						)}
					</div>
				</div>
			</ChatActionsMenu>

			{hasChildren && isExpanded && (
				<SubagentRows
					childIDs={childIDs}
					depth={depth + 1}
					parentTitle={chat.title}
				/>
			)}
		</div>
	);
};

type SubagentRowsProps = {
	readonly childIDs: readonly string[];
	readonly depth: number;
	readonly parentTitle: string;
};

/**
 * Lists a chat's subagents, capped at SUBAGENT_ROW_CAP rows until the user
 * shows the rest. The active subagent always shows.
 */
const SubagentRows: React.FC<SubagentRowsProps> = ({
	childIDs,
	depth,
	parentTitle,
}) => {
	const { chatById, activeChatId } = useChatTree();
	const [showAll, setShowAll] = useState(false);
	const cappedChildIDs = childIDs.filter(
		(childID, index) => index < SUBAGENT_ROW_CAP || childID === activeChatId,
	);
	// Counted against the cap even when every row shows, so the toggle stays
	// rendered after expanding and keeps focus.
	const hiddenCount = childIDs.length - cappedChildIDs.length;
	const shownChildIDs = showAll ? childIDs : cappedChildIDs;

	return (
		<div className="relative flex flex-col">
			{shownChildIDs.map((childID) => {
				const childChat = chatById.get(childID);
				if (!childChat) return null;
				return (
					<ChatTreeNode key={childChat.id} chat={childChat} depth={depth} />
				);
			})}
			{hiddenCount > 0 && (
				<SubagentRowsToggle
					depth={depth}
					hiddenCount={hiddenCount}
					showAll={showAll}
					onToggle={() => setShowAll(!showAll)}
					parentTitle={parentTitle}
				/>
			)}
		</div>
	);
};

type SubagentRowsToggleProps = {
	readonly depth: number;
	readonly hiddenCount: number;
	readonly showAll: boolean;
	readonly onToggle: () => void;
	readonly parentTitle: string;
};

/** Shows and hides the subagent rows past the cap, lined up with their titles. */
const SubagentRowsToggle: React.FC<SubagentRowsToggleProps> = ({
	depth,
	hiddenCount,
	showAll,
	onToggle,
	parentTitle,
}) => (
	<div className="-mx-2 flex items-center gap-1.5 pl-3 pr-3.5">
		<div
			className="size-5 shrink-0"
			style={{ marginLeft: depth * CHILD_INDENT_PX }}
		/>
		<Button
			variant="subtle"
			size="sm"
			aria-expanded={showAll}
			onClick={onToggle}
			className="h-6 min-w-0 px-0 text-[13px] font-normal"
		>
			{showAll ? "Show fewer" : `Show ${hiddenCount} more`}{" "}
			<span className="sr-only">
				{hiddenCount === 1 && !showAll ? "subagent" : "subagents"} of{" "}
				{parentTitle}
			</span>
		</Button>
	</div>
);
