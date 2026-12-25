import { cn } from "cn";
import {
	ChevronDownIcon,
	ChevronRightIcon,
	EllipsisVerticalIcon,
	PencilLineIcon,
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
import { workspaceUploadDraftStorageKey } from "../../../hooks/useWorkspaceFileUploads";
import {
	chatDraftAttachmentStorageKey,
	pruneExpiredChatDraftAttachments,
} from "../../../utils/chatDraftAttachmentStorage";
import {
	draftInputStorageKey,
	useHasStoredDraft,
} from "../../../utils/draftStorage";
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

/** The open chat shows its draft in the composer, so only other rows mark one. */
const useShowsUnsentDraft = (chat: Chat, isActiveChat: boolean) => {
	const { id, organization_id, workspace_id } = chat;
	// Storage drops expired attachment drafts only when a chat restores its draft.
	useEffect(() => {
		pruneExpiredChatDraftAttachments(organization_id, id);
	}, [organization_id, id]);
	const hasStoredDraft = useHasStoredDraft([
		draftInputStorageKey(id),
		chatDraftAttachmentStorageKey(organization_id, id),
		...(workspace_id ? [workspaceUploadDraftStorageKey(id, workspace_id)] : []),
	]);
	return hasStoredDraft && !isActiveChat;
};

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
		chatById,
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
	const showsUnreadDot = chat.has_unread && !isActiveChat;
	const showsUnsentDraft = useShowsUnsentDraft(chat, isActiveChat);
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
									{showsUnreadDot && <span className="sr-only">(unread)</span>}
									{showsUnsentDraft && (
										<span className="sr-only">(unsent draft)</span>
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
					<div className="relative my-1 flex shrink-0 flex-col items-end self-stretch">
						<ChatRowIndicators
							chatId={chat.id}
							isArchiving={isArchivingThisChat}
							isShared={isSharedChat}
							showsUnreadDot={showsUnreadDot}
							showsUnsentDraft={showsUnsentDraft}
						/>
						{!isArchivingThisChat && (
							<ChatActionsMenu
								{...sharedMenuItemProps}
								contentClassName="max-w-72 **:[[role=menuitem]]:text-[13px]"
							>
								<Button
									size="icon"
									variant="subtle"
									className={cn(
										"absolute inset-0 flex h-6 w-full min-w-0 justify-end rounded-none px-0 opacity-0 text-content-secondary hover:text-content-primary [@media(hover:hover)]:group-hover:opacity-100 group-has-focus-visible:opacity-100 data-[state=open]:opacity-100 group-data-[state=open]:opacity-100",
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
				<div className="relative flex flex-col">
					{childIDs.map((childID) => {
						const childChat = chatById.get(childID);
						if (!childChat) return null;
						return (
							<ChatTreeNode
								key={childChat.id}
								chat={childChat}
								depth={depth + 1}
							/>
						);
					})}
				</div>
			)}
		</div>
	);
};

type ChatRowIndicatorsProps = {
	readonly chatId: string;
	readonly isArchiving: boolean;
	readonly isShared: boolean;
	readonly showsUnreadDot: boolean;
	readonly showsUnsentDraft: boolean;
};

/** A draft pencil moves to the second line when the unread dot holds the top slot. */
const ChatRowIndicators: React.FC<ChatRowIndicatorsProps> = ({
	chatId,
	isArchiving,
	isShared,
	showsUnreadDot,
	showsUnsentDraft,
}) => {
	const draftIcon = (
		<PencilLineIcon
			className="size-3 text-content-secondary/70"
			strokeWidth={1.5}
			aria-hidden="true"
		/>
	);
	const showsDraftBelowDot = showsUnreadDot && showsUnsentDraft;

	return (
		<>
			<div className="flex h-6 w-7 shrink-0 items-center justify-end">
				{isArchiving ? (
					<Spinner className="h-3.5 w-3.5 text-content-secondary" loading />
				) : (
					(showsUnreadDot || showsUnsentDraft) && (
						<span
							className={cn(
								"flex w-3.5 shrink-0 justify-center",
								// The unread dot or draft pencil swaps out for the actions
								// trigger on hover, keyboard focus, or while a menu is open.
								"[@media(hover:hover)]:group-hover:hidden group-has-focus-visible:hidden group-data-[state=open]:hidden group-has-data-[state=open]:hidden",
							)}
						>
							{showsUnreadDot ? (
								<span
									className="size-2 rounded-full bg-content-link"
									data-testid={`unread-indicator-${chatId}`}
									aria-hidden="true"
								/>
							) : (
								draftIcon
							)}
						</span>
					)
				)}
			</div>
			{(isShared || showsDraftBelowDot) && (
				<div className="mt-auto flex items-center gap-1">
					{showsDraftBelowDot && (
						// The dot's 14px slot, so the pencil shares its center.
						<span className="flex w-3.5 shrink-0 justify-center">
							{draftIcon}
						</span>
					)}
					{isShared && (
						<UsersIcon
							className="size-3.5 text-content-secondary"
							aria-label="Shared chat"
						/>
					)}
				</div>
			)}
		</>
	);
};
