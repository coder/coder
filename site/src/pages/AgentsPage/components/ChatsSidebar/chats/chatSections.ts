import type { Chat } from "#/api/typesGenerated";
import {
	AGENT_CHAT_STATUS_GROUP_ORDER,
	type AgentSidebarGroupBy,
} from "../../../utils/agentSidebarFilters";
import { getTimeGroup, TIME_GROUPS } from "../../../utils/timeGroups";
import { getChatStatusDisplay } from "../tree/statusConfig";
import { compareChatsByRecentActivity } from "./projectGrouping";

/** Names the section that lists chats other users shared with the user. */
export const SHARED_WITH_YOU_SECTION_KEY = "Shared with you";

type ChatSection = {
	readonly key: string;
	readonly label: string;
	readonly chats: readonly Chat[];
};

/** A chat's ID and the sidebar section that lists it. */
type SectionedChatId = {
	readonly id: string;
	readonly sectionKey: string;
};

const sectionKeysOf = (groupBy: AgentSidebarGroupBy): readonly string[] =>
	groupBy === "chat_status"
		? AGENT_CHAT_STATUS_GROUP_ORDER.map(
				(status) => getChatStatusDisplay(status).label,
			)
		: TIME_GROUPS;

/**
 * Pairs each chat's ID with its section: Shared with you for the shared
 * chats, then the user's own chats by date or status, in display order.
 * Each section lists its most recently active chat first, because a watch
 * event updates a cached row without moving it.
 */
export const toSectionedChatIds = (
	ownChats: readonly Chat[],
	sharedChats: readonly Chat[],
	groupBy: AgentSidebarGroupBy,
): SectionedChatId[] => {
	const sectionKeyOf = (chat: Chat) =>
		groupBy === "chat_status"
			? getChatStatusDisplay(chat.status).label
			: getTimeGroup(chat.updated_at);
	const byRecentActivity = (chats: readonly Chat[]) =>
		[...chats].sort(compareChatsByRecentActivity);
	const ownChatsByRecentActivity = byRecentActivity(ownChats);
	return [
		...byRecentActivity(sharedChats).map((chat) => ({
			id: chat.id,
			sectionKey: SHARED_WITH_YOU_SECTION_KEY,
		})),
		...sectionKeysOf(groupBy).flatMap((sectionKey) =>
			ownChatsByRecentActivity
				.filter((chat) => sectionKeyOf(chat) === sectionKey)
				.map((chat) => ({ id: chat.id, sectionKey })),
		),
	];
};

/** Gives the position of a section in the sidebar, Shared with you first. */
export const chatSectionIndex = (
	sectionKey: string,
	groupBy: AgentSidebarGroupBy,
): number =>
	[SHARED_WITH_YOU_SECTION_KEY, ...sectionKeysOf(groupBy)].indexOf(sectionKey);

/** Lists the current chats of one section, in order. */
export const chatsInSection = (
	entries: readonly SectionedChatId[],
	sectionKey: string,
	chatById: ReadonlyMap<string, Chat>,
): Chat[] =>
	entries.flatMap((entry) => {
		const chat =
			entry.sectionKey === sectionKey ? chatById.get(entry.id) : undefined;
		return chat ? [chat] : [];
	});

/** Groups the user's own chats into the date or status sections that have any. */
export const toChatSections = (
	entries: readonly SectionedChatId[],
	groupBy: AgentSidebarGroupBy,
	chatById: ReadonlyMap<string, Chat>,
): ChatSection[] =>
	sectionKeysOf(groupBy)
		.map((sectionKey) => ({
			key: sectionKey,
			label: sectionKey,
			chats: chatsInSection(entries, sectionKey, chatById),
		}))
		.filter((section) => section.chats.length > 0);
