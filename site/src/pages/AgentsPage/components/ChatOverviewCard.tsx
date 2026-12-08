import { cn } from "cn";
import dayjs, { type Dayjs } from "dayjs";
import { ListIcon } from "lucide-react";
import { useState } from "react";
import {
	type UseQueryResult,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { useOutletContext } from "react-router";
import { getErrorMessage } from "#/api/errors";
import { chatCost } from "#/api/queries/chats";
import {
	preferenceSettings,
	updatePreferenceSettings,
} from "#/api/queries/users";
import type {
	Chat,
	ChatCost,
	ChatOverviewSection,
	Workspace,
	WorkspaceAgent,
	WorkspaceAgentRepoChanges,
} from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { toast } from "#/components/Toaster/toast";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useTime } from "#/hooks/useTime";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { useChatAttachments } from "../hooks/useChatAttachments";
import {
	getPersistedCollapsedOverviewSections,
	savePersistedCollapsedOverviewSections,
} from "../utils/overviewCardStorage";
import { defaultOverviewSectionOrder } from "../utils/overviewSectionOrder";
import { getOverviewWorkspaceStatus } from "../utils/overviewWorkspaceStatus";
import { prNumber } from "../utils/pullRequest";
import { getChatCostTreeID } from "./ChatConversation/chatHelpers";
import {
	type ChatStore,
	selectSubagentStatusOverrides,
	useChatSelector,
} from "./ChatConversation/chatStore";
import {
	chatOverviewCardPositionClassName,
	chatOverviewHiddenWhenNarrowClassName,
} from "./ChatOverviewCardShell";
import {
	type ChatOverview,
	ChatOverviewCardView,
	type OverviewTarget,
} from "./ChatOverviewCardView";
import { countRepoChanges, repoLabel } from "./GitPanel/gitViews";

/** The card's stored open state and the handler that flips it. */
export type ChatOverviewToggleProps = {
	isOpen: boolean;
	/** The card's `id`, named in `aria-controls` while the card shows. */
	cardId: string;
	onToggle: () => void;
};

/** The top bar button that shows and hides the card. */
export const ChatOverviewToggle: React.FC<ChatOverviewToggleProps> = ({
	isOpen,
	cardId,
	onToggle,
}) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<Button
				variant="subtle"
				size="icon"
				onClick={onToggle}
				className={cn(
					"size-7 text-content-secondary hover:text-content-primary",
					isOpen && "bg-surface-secondary text-content-primary",
					chatOverviewHiddenWhenNarrowClassName,
				)}
				aria-label="Toggle overview"
				aria-expanded={isOpen}
				aria-controls={isOpen ? cardId : undefined}
			>
				<ListIcon className="size-4" />
			</Button>
		</TooltipTrigger>
		<TooltipContent side="bottom">Toggle overview</TooltipContent>
	</Tooltip>
);

type ChatOverviewCardProps = {
	id: string;
	chat: Chat;
	store: ChatStore;
	/** Absent when the chat has no workspace or it has not loaded yet. */
	workspace: Workspace | undefined;
	/** The agent the chat runs on. Absent until its build has an agent. */
	workspaceAgent: WorkspaceAgent | undefined;
	isWorkspaceError: boolean;
	repositories: ReadonlyMap<string, WorkspaceAgentRepoChanges>;
	hasMoreMessages: boolean;
	onOpenTarget: (target: OverviewTarget) => void;
};

/**
 * Owns the data hooks, so a new message renders this card again and not the
 * whole page view.
 */
export const ChatOverviewCard: React.FC<ChatOverviewCardProps> = ({
	id,
	chat,
	store,
	workspace,
	workspaceAgent,
	isWorkspaceError,
	repositories,
	hasMoreMessages,
	onOpenTarget,
}) => {
	// The countdown to the workspace's stop shows whole minutes.
	const now = useTime(() => dayjs(), { interval: 30_000 });
	const overviewWorkspace = getOverviewWorkspace(
		{ workspace, workspaceAgent, isWorkspaceError },
		now,
	);
	const isWorkspacePending =
		Boolean(chat.workspace_id) && overviewWorkspace === undefined;
	const [collapsedSections, setCollapsedSections] = useState(() =>
		getPersistedCollapsedOverviewSections(chat.id),
	);
	const toggleSection = (section: ChatOverviewSection) => {
		const next = collapsedSections.includes(section)
			? collapsedSections.filter((id) => id !== section)
			: [...collapsedSections, section];
		savePersistedCollapsedOverviewSections(chat.id, next);
		setCollapsedSections(next);
	};
	const queryClient = useQueryClient();
	// A move saves the whole order, so the sections can only move once the
	// saved order has loaded.
	const savedOrder = useQuery(preferenceSettings()).data
		?.chat_overview_section_order;
	// Shows a move at once. Cleared when the move's save settles: by then the
	// saved order has the move, or the save failed and the card returns to
	// the saved order.
	const [movedOrder, setMovedOrder] =
		useState<readonly ChatOverviewSection[]>();
	const reorderMutation = useMutation({
		...updatePreferenceSettings(queryClient),
		// One save at a time, so the last move is the one the server keeps.
		scope: { id: "chat-overview-section-order" },
		onError: (error) => {
			toast.error(getErrorMessage(error, "Failed to save the section order."));
		},
		// A newer move keeps showing while its own save is still on the way.
		onSettled: (_settings, _error, { chat_overview_section_order: order }) => {
			setMovedOrder((current) => (current === order ? undefined : current));
		},
	});
	const reorderSections = (order: ChatOverviewSection[]) => {
		setMovedOrder(order);
		reorderMutation.mutate({ chat_overview_section_order: order });
	};
	const showCost = Boolean(useFeatureVisibility().aibridge);
	const costQuery = useQuery({
		...chatCost(getChatCostTreeID(chat) ?? chat.id),
		enabled: showCost,
	});
	const statusOverrides = useChatSelector(store, selectSubagentStatusOverrides);
	const { activeChatChildren } =
		useOutletContext<AgentsPageOutletContext | undefined>() ?? {};
	const { attachments, earlierAttachmentsRequest } = useChatAttachments({
		chatId: chat.id,
		store,
		hasMoreMessages,
		enabled: true,
	});

	const overview: ChatOverview = {
		cost: getOverviewCost(showCost, costQuery),
		isSubagent: Boolean(chat.parent_chat_id),
		workspace: overviewWorkspace,
		repos: [...repositories]
			.map(([root, repo]) => ({
				root,
				name: repoLabel(root),
				branch: repo.branch.trim(),
				...countRepoChanges(repo),
			}))
			.sort((a, b) => a.root.localeCompare(b.root)),
		// Branch rows have no number, so they stay out.
		pullRequests: (chat.diff_statuses ?? []).flatMap((status) => {
			const number = prNumber(status);
			return number ? [{ number, status }] : [];
		}),
		subagents: (activeChatChildren ?? chat.children).map((child) => ({
			id: child.id,
			title: child.title,
			status: statusOverrides.get(child.id) ?? child.status,
		})),
		attachments: attachments ?? [],
	};

	return (
		<ChatOverviewCardView
			id={id}
			overview={overview}
			isLoading={
				(showCost && costQuery.isPending) ||
				isWorkspacePending ||
				earlierAttachmentsRequest.isLoading
			}
			earlierAttachmentsRequest={earlierAttachmentsRequest}
			sectionOrder={movedOrder ?? savedOrder ?? defaultOverviewSectionOrder}
			onReorderSections={savedOrder ? reorderSections : undefined}
			collapsedSections={collapsedSections}
			onToggleSection={toggleSection}
			onOpenTarget={onOpenTarget}
			className={chatOverviewCardPositionClassName}
		/>
	);
};

/**
 * The cost row's state. A failed refetch keeps the cost that loaded, and a
 * chat without AI Gateway requests has no cost row.
 */
export const getOverviewCost = (
	showCost: boolean,
	costQuery: Pick<UseQueryResult<ChatCost>, "isError" | "data">,
): ChatOverview["cost"] => {
	if (!showCost) {
		return undefined;
	}
	const { data } = costQuery;
	if (!data) {
		return costQuery.isError ? "unavailable" : undefined;
	}
	// The endpoint always returns a row, so a chat without requests reports
	// zero rather than nothing.
	return data.request_count === 0 ? undefined : data;
};

/**
 * The workspace cell's state. A failed refetch keeps the workspace that
 * loaded, and a chat without a workspace has no workspace cell.
 */
export const getOverviewWorkspace = (
	{
		workspace,
		workspaceAgent,
		isWorkspaceError,
	}: Pick<
		ChatOverviewCardProps,
		"workspace" | "workspaceAgent" | "isWorkspaceError"
	>,
	now: Dayjs,
): ChatOverview["workspace"] => {
	if (!workspace) {
		return isWorkspaceError ? "unavailable" : undefined;
	}
	return {
		name: workspace.name,
		href: `/@${workspace.owner_name}/${workspace.name}`,
		status: getOverviewWorkspaceStatus(workspace, workspaceAgent, now),
	};
};
