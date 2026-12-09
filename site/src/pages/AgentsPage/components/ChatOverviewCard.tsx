import { type UseQueryResult, useQuery } from "react-query";
import { useOutletContext } from "react-router";
import { chatCost } from "#/api/queries/chats";
import type {
	Chat,
	ChatCost,
	WorkspaceAgentRepoChanges,
} from "#/api/typesGenerated";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { useChatAttachments } from "../hooks/useChatAttachments";
import { prNumber } from "../utils/pullRequest";
import { getChatCostTreeID } from "./ChatConversation/chatHelpers";
import {
	type ChatStore,
	selectSubagentStatusOverrides,
	useChatSelector,
} from "./ChatConversation/chatStore";
import { chatOverviewCardPositionClassName } from "./ChatOverviewCardShell";
import {
	type ChatOverview,
	ChatOverviewCardView,
	type OverviewTarget,
} from "./ChatOverviewCardView";
import { countRepoChanges, repoLabel } from "./GitPanel/gitViews";

type ChatOverviewCardProps = {
	ref?: React.Ref<HTMLElement>;
	id: string;
	chat: Chat;
	store: ChatStore;
	repositories: ReadonlyMap<string, WorkspaceAgentRepoChanges>;
	hasMoreMessages: boolean;
	onOpenTarget: (target: OverviewTarget) => void;
};

/**
 * Owns the data hooks, so a new message renders this card again and not the
 * whole page view.
 */
export const ChatOverviewCard: React.FC<ChatOverviewCardProps> = ({
	ref,
	id,
	chat,
	store,
	repositories,
	hasMoreMessages,
	onOpenTarget,
}) => {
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
			ref={ref}
			id={id}
			overview={overview}
			isLoading={
				(showCost && costQuery.isPending) || earlierAttachmentsRequest.isLoading
			}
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
