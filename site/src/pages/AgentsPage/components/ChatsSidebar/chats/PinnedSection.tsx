import { cn } from "cn";
import { useId, useRef } from "react";
import type { Chat } from "#/api/typesGenerated";
import { Separator } from "#/components/Separator/Separator";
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
	// The section goes away when its last pin does, or when a load that showed
	// it finds no pins. React runs ref cleanups before it removes the node, so
	// focus has not fallen to the page body yet. A re-render runs the cleanup
	// too, but leaves the node connected.
	const sectionRef = (node: HTMLDivElement) => () => {
		if (!node.contains(document.activeElement)) {
			return;
		}
		queueMicrotask(() => {
			if (!node.isConnected && document.activeElement === document.body) {
				focusFallback();
			}
		});
	};
	const focusAfterLastFolder =
		pinnedChats.length > 0 ? () => toggleRef.current?.focus() : focusFallback;
	return (
		<div ref={sectionRef} className="not-first:mt-3">
			<PinnedSectionDropArea
				isExpanded={expanded}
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
					{projectFolders && (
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
								focusUnpinFallback={focusAfterLastFolder}
							/>
						</div>
					)}
				</>
			)}
		</div>
	);
};
