import type { Chat } from "#/api/typesGenerated";
import { getOwnPinnedChats, isOwnPinnedChat } from "./pinnedChats";

/**
 * Orders chats by most recent activity first, as the chat list endpoint
 * does for unpinned chats. Array sort is stable, so chats with the same
 * updated_at keep the order the server listed them in.
 */
export const compareChatsByRecentActivity = (a: Chat, b: Chat): number =>
	Date.parse(b.updated_at) - Date.parse(a.updated_at);

/**
 * Orders chats as the chat list endpoint does: the viewer's pinned chats in
 * pin order, then the rest by most recent activity. Watch events change
 * updated_at in cached rows without moving them, so a list read from the
 * cache sorts again to match the server.
 */
export const sortChatsInListOrder = (
	chats: readonly Chat[],
	currentUserId: string,
): Chat[] => [
	...getOwnPinnedChats(chats, currentUserId),
	...chats
		.filter((chat) => !isOwnPinnedChat(chat, currentUserId))
		.sort(compareChatsByRecentActivity),
];
