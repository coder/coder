import type { Chat } from "#/api/typesGenerated";
import { compareTimestamps } from "#/utils/time";
import { getOwnPinnedChats, isOwnPinnedChat } from "./pinnedChats";

/**
 * Orders chats by the most recently started turn first, as the chat list
 * endpoint does for unpinned chats. Array sort is stable, so chats with the
 * same turn_started_at keep the order the server listed them in.
 */
export const compareChatsByTurnStart = (a: Chat, b: Chat): number =>
	compareTimestamps(b.turn_started_at, a.turn_started_at);

/**
 * Orders chats as the chat list endpoint does: the viewer's pinned chats in
 * pin order, then the rest by most recent turn. Watch events change
 * turn_started_at in cached rows without moving them, so a list read from
 * the cache sorts again to match the server.
 */
export const sortChatsInListOrder = (
	chats: readonly Chat[],
	currentUserId: string,
): Chat[] => [
	...getOwnPinnedChats(chats, currentUserId),
	...chats
		.filter((chat) => !isOwnPinnedChat(chat, currentUserId))
		.sort(compareChatsByTurnStart),
];
