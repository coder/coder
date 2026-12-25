import { useState } from "react";
import {
	type UseQueryResult,
	useMutation,
	useQuery,
	useQueryClient,
} from "react-query";
import { useOutletContext } from "react-router";
import { getErrorMessage } from "#/api/errors";
import { chatAutomationsForChat } from "#/api/queries/chatAutomations";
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
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useTime } from "#/hooks/useTime";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { useChatAttachments } from "../hooks/useChatAttachments";
import type { UseGitWatcherResult } from "../hooks/useGitWatcher";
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
	workspace: Workspace | undefined;
	workspaceAgent: WorkspaceAgent | undefined;
	/** The chat has a workspace, but it could not be loaded. */
	isWorkspaceUnavailable: boolean;
	gitWatcher: Pick<UseGitWatcherResult, "repositories" | "staleRepoRoots">;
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
	workspace,
	workspaceAgent,
	isWorkspaceUnavailable,
	gitWatcher,
	hasMoreMessages,
	onOpenTarget,
}) => {
	const automations = useOverviewAutomations(chat);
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
		});

	const isWorkspaceLoading =
		Boolean(chat.workspace_id) && !workspace && !isWorkspaceUnavailable;

	const overview: ChatOverview = {
		automations: automations.data,
		cost: getOverviewCost(showCost, costQuery),
		isSubagent: Boolean(chat.parent_chat_id),
		workspace: getOverviewWorkspace(
			workspace,
			workspaceAgent,
			isWorkspaceUnavailable,
			now,
		),
		repos: getOverviewRepos(gitWatcher),
		branches: chat.diff_statuses ?? [],
		primaryBranch: chat.diff_status,
		subagents: (activeChatChildren ?? chat.children).map((child) => ({
			id: child.id,
			title: child.title,
			status: statusOverrides.get(child.id) ?? child.status,
		})),
		...getOverviewAttachments(attachments, evictedFileIds, chat, user.id),
	};

	return (
		<ChatOverviewCardView
			ref={ref}
			id={id}
			overview={overview}
			isLoading={[
				showCost && costQuery.isPending,
				automations.isPending,
				isWorkspaceLoading,
				earlierAttachmentsRequest.isLoading,
			].some(Boolean)}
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

const useOverviewAutomations = (chat: Chat) => {
	const enabled = useDashboard().experiments.includes("chat-automations");
	const query = useQuery({
		...chatAutomationsForChat(chat.organization_id, chat.id),
		enabled,
		// A mutation can retarget a cached row before its refresh succeeds.
		select: (items) =>
			items
				.filter(
					(item) =>
						item.target_chat_id === chat.id || item.id === chat.automation_id,
				)
				.map(({ id, organization_id, name, enabled, kind }) => ({
					id,
					name,
					enabled,
					organization_id,
					kind,
					createdChat: id === chat.automation_id,
				})),
	});
	// Keep the failure and retry control visible while a retry is pending.
	const failure: ChatOverview["automations"] =
		query.errorUpdatedAt > 0
			? {
					status: "unavailable",
					isRetrying: query.isFetching,
					retry: query.refetch,
				}
			: undefined;
	const data = enabled ? (query.data ?? failure) : undefined;
	return { data, isPending: enabled && query.isPending && data === undefined };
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

const getOverviewRepos = ({
	repositories,
	staleRepoRoots,
}: ChatOverviewCardProps["gitWatcher"]): ChatOverview["repos"] =>
	(staleRepoRoots ?? [...repositories.keys()])
		.toSorted((a, b) => a.localeCompare(b))
		.map((root) => {
			const repo = staleRepoRoots ? undefined : repositories.get(root);
			const name = repoLabel(root);
			if (!repo) return { root, name, lastKnown: true };
			return {
				root,
				name,
				branch: repo.branch.trim(),
				...countRepoChanges(repo),
			};
		});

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
