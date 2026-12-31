import { useState } from "react";
import type { ChatTree } from "./chatTree";

const ancestorsOf = (
	chatId: string | undefined,
	parentById: ChatTree["parentById"],
): Set<string> => {
	const ancestorIds = new Set<string>();
	let cursor = chatId ? parentById.get(chatId) : undefined;
	while (cursor && !ancestorIds.has(cursor)) {
		ancestorIds.add(cursor);
		cursor = parentById.get(cursor);
	}
	return ancestorIds;
};

/**
 * Tracks which chats list their subagents in the sidebar. Opening a subagent
 * expands its ancestors. Ancestors expanded that way collapse again once the
 * user opens a chat outside them, unless the user toggled them first.
 */
export const useSubagentExpansion = (
	activeChatId: string | undefined,
	parentById: ChatTree["parentById"],
) => {
	const [expandedById, setExpandedById] = useState<Record<string, boolean>>({});
	const [autoExpandedIds, setAutoExpandedIds] = useState<ReadonlySet<string>>(
		new Set(),
	);
	// Adjusts only when activeChatId changes, so a collapse made while viewing
	// a chat is kept.
	const [seenActiveChatId, setSeenActiveChatId] = useState<string>();
	if (activeChatId !== seenActiveChatId) {
		setSeenActiveChatId(activeChatId);
		const ancestorIds = ancestorsOf(activeChatId, parentById);
		const staysOpen = (id: string) =>
			id === activeChatId || ancestorIds.has(id);
		const collapsingIds = [...autoExpandedIds].filter((id) => !staysOpen(id));
		const expandingIds = [...ancestorIds].filter((id) => !expandedById[id]);
		setExpandedById({
			...expandedById,
			...Object.fromEntries(collapsingIds.map((id) => [id, false])),
			...Object.fromEntries(expandingIds.map((id) => [id, true])),
		});
		setAutoExpandedIds(
			new Set([...[...autoExpandedIds].filter(staysOpen), ...expandingIds]),
		);
	}

	const toggleExpanded = (chatID: string) => {
		setExpandedById((prev) => ({ ...prev, [chatID]: !prev[chatID] }));
		setAutoExpandedIds((prev) => {
			const next = new Set(prev);
			next.delete(chatID);
			return next;
		});
	};

	return { expandedById, toggleExpanded };
};
