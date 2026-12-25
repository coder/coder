import { useState } from "react";
import type { Chat } from "#/api/typesGenerated";
import { useListInteraction } from "../../../hooks/useListInteraction";
import { useStableOrder } from "../../../hooks/useStableOrder";
import type { AgentSidebarFilters } from "../../../utils/agentSidebarFilters";
import {
	chatSectionIndex,
	chatsInSection,
	SHARED_WITH_YOU_SECTION_KEY,
	toChatSections,
	toSectionedChatIds,
} from "./chatSections";

type UseStableChatSectionsOptions = {
	readonly ownChats: readonly Chat[];
	readonly sharedChats: readonly Chat[];
	readonly sidebarFilters: AgentSidebarFilters;
	readonly chatById: ReadonlyMap<string, Chat>;
	readonly activeChatId: string | undefined;
};

/**
 * Groups the sidebar's chats into sections that hold their order while the
 * user interacts with the list, so updates cannot move a row under the
 * cursor. Spread `listProps` on the list and call `onDragStart`/`onDragEnd`.
 */
export const useStableChatSections = ({
	ownChats,
	sharedChats,
	sidebarFilters,
	chatById,
	activeChatId,
}: UseStableChatSectionsOptions) => {
	const { isInteracting, listProps } = useListInteraction();
	const [isDragging, setIsDragging] = useState(false);
	const isOrderFrozen = isInteracting || isDragging;
	const sectionedChatIds = useStableOrder(
		toSectionedChatIds(ownChats, sharedChats, sidebarFilters.groupBy),
		{
			getId: (entry) => entry.id,
			frozen: isOrderFrozen,
			keep: (frozenEntry, entry) => ({
				...entry,
				sectionKey: frozenEntry.sectionKey,
			}),
			showsWhileFrozen: (entry) => entry.id === activeChatId,
			sectionIndexOf: (entry) =>
				chatSectionIndex(entry.sectionKey, sidebarFilters.groupBy),
			resetKey: JSON.stringify(sidebarFilters),
		},
	);
	return {
		chatSections: toChatSections(
			sectionedChatIds,
			sidebarFilters.groupBy,
			chatById,
		),
		sharedWithYouChats: chatsInSection(
			sectionedChatIds,
			SHARED_WITH_YOU_SECTION_KEY,
			chatById,
		),
		isOrderFrozen,
		listProps,
		onDragStart: () => setIsDragging(true),
		onDragEnd: () => setIsDragging(false),
	};
};
