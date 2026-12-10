import { cn } from "cn";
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
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useTime } from "#/hooks/useTime";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { useChatAttachments } from "../hooks/useChatAttachments";
import { getOverviewAttachments } from "../utils/overviewAttachments";
import {
	getPersistedCollapsedSections,
	setPersistedSectionCollapsed,
} from "../utils/overviewCardStorage";
import {
	type OverviewSectionId,
	resolveOverviewSectionOrder,
} from "../utils/overviewSections";
import { getOverviewWorkspaceStatus } from "../utils/overviewWorkspace";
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
	workspace: Workspace | undefined;
	workspaceAgent: WorkspaceAgent | undefined;
	/** The chat has a workspace, but it could not be loaded. */
	isWorkspaceUnavailable: boolean;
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
	isWorkspaceUnavailable,
	repositories,
	hasMoreMessages,
	onOpenTarget,
}) => {
	const showCost = Boolean(useFeatureVisibility().aibridge);
	const costQuery = useQuery({
		...chatCost(getChatCostTreeID(chat) ?? chat.id),
		enabled: showCost,
	});
	// The countdown to the workspace's stop needs the minute to move.
	const now = useTime(() => Date.now(), {
		interval: 30_000,
		disabled: !workspace?.latest_build.deadline,
	});
	const [collapsedSections, setCollapsedSections] = useState(() =>
		getPersistedCollapsedSections(chat.id),
	);
	// The next state comes from what the card shows, not from storage, which
	// another tab may have changed since.
	const toggleSection = (section: OverviewSectionId) => {
		const wasCollapsed = collapsedSections.includes(section);
		const next = wasCollapsed
			? collapsedSections.filter((collapsed) => collapsed !== section)
			: [...collapsedSections, section];
		setCollapsedSections(next);
		setPersistedSectionCollapsed(chat.id, section, !wasCollapsed);
	};
	const queryClient = useQueryClient();
	const preferencesQuery = useQuery(preferenceSettings());
	// One scope, so two quick drops save in the order they happened.
	const sectionOrderMutation = useMutation({
		...updatePreferenceSettings(queryClient),
		scope: { id: "chat-overview-section-order" },
		onError: (error) =>
			toast.error(getErrorMessage(error, "Failed to save section order.")),
	});
	// The save stays pending until the preferences refetch returns, so the
	// dropped order shows until the stored one matches it.
	const storedSectionOrder = sectionOrderMutation.isPending
		? sectionOrderMutation.variables.chat_overview_section_order
		: preferencesQuery.data?.chat_overview_section_order;
	const statusOverrides = useChatSelector(store, selectSubagentStatusOverrides);
	const { activeChatChildren } =
		useOutletContext<AgentsPageOutletContext | undefined>() ?? {};
	const { user } = useAuthenticated();
	const { attachments, evictedFileIds, earlierAttachmentsRequest } =
		useChatAttachments({
			chatId: chat.id,
			store,
			chatFiles: chat.files,
			hasMoreMessages,
			enabled: true,
		});

	const isWorkspaceLoading =
		Boolean(chat.workspace_id) && !workspace && !isWorkspaceUnavailable;

	const overview: ChatOverview = {
		cost: getOverviewCost(showCost, costQuery),
		isSubagent: Boolean(chat.parent_chat_id),
		workspace: getOverviewWorkspace(
			workspace,
			workspaceAgent,
			isWorkspaceUnavailable,
			now,
		),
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
		...getOverviewAttachments(attachments, evictedFileIds, chat, user.id),
	};

	return (
		<ChatOverviewCardView
			id={id}
			overview={overview}
			isLoading={
				(showCost && costQuery.isPending) ||
				isWorkspaceLoading ||
				earlierAttachmentsRequest.isLoading
			}
			sectionOrder={resolveOverviewSectionOrder(storedSectionOrder ?? [])}
			onReorderSections={
				// A move saves the whole order, so it waits for the saved one.
				preferencesQuery.data &&
				((order) =>
					sectionOrderMutation.mutate({ chat_overview_section_order: order }))
			}
			collapsedSections={collapsedSections}
			onToggleSection={toggleSection}
			earlierAttachmentsRequest={earlierAttachmentsRequest}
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

const getOverviewWorkspace = (
	workspace: Workspace | undefined,
	workspaceAgent: WorkspaceAgent | undefined,
	isWorkspaceUnavailable: boolean,
	now: number,
): ChatOverview["workspace"] => {
	if (!workspace) {
		return isWorkspaceUnavailable ? "unavailable" : undefined;
	}
	return {
		name: workspace.name,
		href: `/@${workspace.owner_name}/${workspace.name}`,
		status: getOverviewWorkspaceStatus(workspace, workspaceAgent, now),
	};
};
