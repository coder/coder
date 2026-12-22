import { cn } from "cn";
import { useId, useRef } from "react";
import type { Chat } from "#/api/typesGenerated";
import { Separator } from "#/components/Separator/Separator";
import { onRemovalWhileFocused } from "../../../utils/focus";
import { ChatTreeNode } from "../tree/ChatTreeNode";
import { SortableChatTreeNode } from "../tree/SortableChatTreeNode";
import {
	ChatSectionHeader,
	getSectionToggleTestId,
	PINNED_SECTION_KEY,
} from "./ChatSectionHeader";
import { PinnedSectionDropArea } from "./PinnedSectionDropArea";
import { ProjectFolders, type ProjectFoldersProps } from "./ProjectFolders";

type PinnedSectionProps = {
	readonly pinnedChats: readonly Chat[];
	readonly canReorderChats: boolean;
	readonly onMovePinnedChat: (chatId: string, to: number) => void;
	/** The pinned project folders, or undefined while projects are off. */
	readonly projectFolders:
		| Omit<ProjectFoldersProps, "focusUnpinFallback">
		| undefined;
	readonly expanded: boolean;
	readonly onToggle: () => void;
	readonly onExpand: () => void;
	/** Moves focus out of the section when it goes away while focused. */
	readonly focusFallback: () => void;
};

/** Lists the pinned chats, then the pinned project folders. */
export const PinnedSection: React.FC<PinnedSectionProps> = ({
	pinnedChats,
	canReorderChats,
	onMovePinnedChat,
	projectFolders,
	expanded,
	onToggle,
	onExpand,
	focusFallback,
}) => {
	const toggleRef = useRef<HTMLButtonElement>(null);
	const projectsLabelId = useId();
	const pinnedProjectCount = projectFolders?.pinnedProjects.length ?? 0;
	const showsProjectsLabel = pinnedChats.length > 0 && pinnedProjectCount > 0;
	const hasProjectsContent =
		pinnedProjectCount > 0 ||
		Boolean(projectFolders?.isLoading) ||
		Boolean(projectFolders?.error);
	return (
		<div ref={onRemovalWhileFocused(focusFallback)} className="not-first:mt-3">
			<PinnedSectionDropArea
				expanded={expanded}
				hasFolders={pinnedProjectCount > 0}
				onExpand={onExpand}
			>
				<ChatSectionHeader
					ref={toggleRef}
					label={PINNED_SECTION_KEY}
					count={pinnedChats.length + pinnedProjectCount}
					expanded={expanded}
					onToggle={onToggle}
					testId={getSectionToggleTestId(PINNED_SECTION_KEY)}
				/>
			</PinnedSectionDropArea>
			{expanded && (
				<>
					<div className="flex flex-col gap-0.5">
						{pinnedChats.map((chat, index) =>
							canReorderChats ? (
								<SortableChatTreeNode
									key={chat.id}
									chat={chat}
									index={index}
									pinCount={pinnedChats.length}
									onMovePin={(to) => onMovePinnedChat(chat.id, to)}
								/>
							) : (
								<ChatTreeNode key={chat.id} chat={chat} />
							),
						)}
					</div>
					{projectFolders && hasProjectsContent && (
						<div role="group" aria-labelledby={projectsLabelId}>
							<div
								className={cn(
									"ml-2 mr-4 flex items-center gap-4 py-1.5 text-xs text-content-secondary",
									!showsProjectsLabel && "sr-only",
								)}
							>
								<Separator className="flex-1" />
								<span id={projectsLabelId}>Projects</span>
								<Separator className="flex-1" />
							</div>
							<ProjectFolders
								{...projectFolders}
								focusUnpinFallback={
									pinnedChats.length > 0
										? () => toggleRef.current?.focus()
										: focusFallback
								}
							/>
						</div>
					)}
				</>
			)}
		</div>
	);
};
