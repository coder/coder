import { cn } from "cn";
import { useId, useRef } from "react";
import type { Chat, User } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { mobileViewportMediaQuery } from "#/utils/mobile";
import { getOwnPinnedChats } from "../../utils/pinnedChats";
import { LoadMoreSentinel } from "../ChatsSidebar/chats/LoadMoreSentinel";
import { MobileChatListScrollArea } from "../MobileChatListScrollArea";
import { ProjectChatRow, type ProjectChatRowActions } from "./ProjectChatRow";

type ProjectChatsListViewProps = {
	/** `undefined` until the first page loads. */
	readonly chats: readonly Chat[] | undefined;
	readonly error: unknown;
	readonly onRetry: () => void;
	readonly hasNextPage: boolean;
	readonly isFetchingNextPage: boolean;
	readonly onLoadMore: () => void;
	readonly currentUser: User;
	/** Omit to hide the row actions menus. */
	readonly actions?: ProjectChatRowActions;
	/** Fetches and shows each chat's AI Gateway cost. */
	readonly showCost: boolean;
};

type ProjectChatRowsProps = Pick<
	ProjectChatsListViewProps,
	"currentUser" | "actions" | "showCost"
> & {
	readonly chats: readonly Chat[];
	readonly onPinChange: (chat: Chat, pinned: boolean) => void;
	readonly onActionsTriggerRef: (
		chat: Chat,
		trigger: HTMLButtonElement | null,
	) => void;
};

const ProjectChatRows: React.FC<ProjectChatRowsProps> = ({
	chats,
	currentUser,
	actions,
	showCost,
	onPinChange,
	onActionsTriggerRef,
}) => (
	<ul className="flex flex-col">
		{chats.map((chat) => (
			<ProjectChatRow
				key={chat.id}
				chat={chat}
				currentUser={currentUser}
				actions={actions}
				showCost={showCost}
				onPinChange={(pinned) => onPinChange(chat, pinned)}
				actionsTriggerRef={(trigger) => onActionsTriggerRef(chat, trigger)}
			/>
		))}
	</ul>
);

type ProjectChatsSectionProps = {
	readonly title: string;
	readonly className?: string;
	/** On mobile, ProjectChatsFrame shows this title above the list. */
	readonly hideTitleOnMobile?: boolean;
	readonly children: React.ReactNode;
};

const ProjectChatsSection: React.FC<ProjectChatsSectionProps> = ({
	title,
	className,
	hideTitleOnMobile = false,
	children,
}) => {
	const headingId = useId();
	const isMobileViewport = useMediaQuery(mobileViewportMediaQuery);
	const hideTitle = hideTitleOnMobile && isMobileViewport;
	return (
		<section
			aria-label={hideTitle ? title : undefined}
			aria-labelledby={hideTitle ? undefined : headingId}
			className={cn("flex flex-col gap-3", className)}
		>
			{!hideTitle && (
				<h2 id={headingId} className="m-0 text-sm text-content-primary">
					{title}
				</h2>
			)}
			{children}
		</section>
	);
};

/** Keeps the Chats title above the scrolling list on mobile. */
const ProjectChatsFrame: React.FC<React.PropsWithChildren> = ({ children }) => {
	const isMobileViewport = useMediaQuery(mobileViewportMediaQuery);
	if (!isMobileViewport) {
		return <div className="flex flex-col gap-8">{children}</div>;
	}
	return (
		<div className="flex min-h-0 flex-1 flex-col">
			<div className="mx-4 mb-1.5 mt-3 flex h-7 shrink-0 items-center">
				<h2 className="m-0 text-sm font-normal leading-6 text-content-secondary">
					Chats
				</h2>
			</div>
			<MobileChatListScrollArea active viewportClassName="pb-16">
				<div className="flex flex-col gap-8 px-4 pb-3">{children}</div>
			</MobileChatListScrollArea>
		</div>
	);
};

/**
 * Only the viewer's own chats go in the Pinned section: pin order is each
 * owner's setting, so another user's pinned chat stays under Chats.
 */
export const ProjectChatsListView: React.FC<ProjectChatsListViewProps> = ({
	chats,
	error,
	onRetry,
	hasNextPage,
	isFetchingNextPage,
	onLoadMore,
	currentUser,
	actions,
	showCost,
}) => {
	const pinnedChats = getOwnPinnedChats(chats ?? [], currentUser.id);
	const pinnedChatIds = new Set(pinnedChats.map((chat) => chat.id));
	const unpinnedChats = (chats ?? []).filter(
		(chat) => !pinnedChatIds.has(chat.id),
	);
	const isShowingChatsSection =
		pinnedChats.length === 0 ||
		unpinnedChats.length > 0 ||
		hasNextPage ||
		Boolean(error);
	// Pinning remounts the row in the other section, removing the trigger its
	// menu returns focus to. The ref callback also runs in the old section.
	const movingChatRef = useRef<{ id: string; pinned: boolean }>(undefined);
	const rowProps = {
		currentUser,
		actions,
		showCost,
		onPinChange: (chat: Chat, pinned: boolean) => {
			movingChatRef.current = { id: chat.id, pinned };
		},
		onActionsTriggerRef: (chat: Chat, trigger: HTMLButtonElement | null) => {
			const moving = movingChatRef.current;
			if (
				trigger &&
				moving?.id === chat.id &&
				pinnedChatIds.has(chat.id) === moving.pinned
			) {
				movingChatRef.current = undefined;
				if (document.activeElement === document.body) {
					trigger.focus();
				}
			}
		},
	};
	const errorAlert = Boolean(error) && (
		<ErrorAlert
			error={error}
			actions={
				<Button size="sm" variant="outline" onClick={onRetry}>
					Retry
				</Button>
			}
		/>
	);

	return (
		<ProjectChatsFrame>
			{pinnedChats.length > 0 && (
				<ProjectChatsSection title="Pinned">
					<ProjectChatRows chats={pinnedChats} {...rowProps} />
				</ProjectChatsSection>
			)}
			{isShowingChatsSection && (
				<ProjectChatsSection title="Chats" className="flex-1" hideTitleOnMobile>
					{chats === undefined ? (
						errorAlert || (
							<div className="flex flex-col">
								{[0, 1, 2].map((index) => (
									<div key={index} className="flex items-center gap-3 py-3">
										<Skeleton
											className="size-3.5 shrink-0"
											variant="circular"
										/>
										<Skeleton variant="text" className="w-1/3" />
									</div>
								))}
							</div>
						)
					) : chats.length === 0 ? (
						<>
							{/* Fills the grid row so the box matches the details panel
							    beside it. */}
							<div className="flex flex-1 items-center justify-center rounded-lg border border-dashed px-4 py-8 text-center text-sm text-content-secondary">
								No chats yet. Every chat will leverage the same settings and
								history.
							</div>
							{errorAlert}
						</>
					) : (
						<>
							{unpinnedChats.length > 0 && (
								<ProjectChatRows chats={unpinnedChats} {...rowProps} />
							)}
							{errorAlert}
							{hasNextPage && !error && (
								<LoadMoreSentinel
									onLoadMore={onLoadMore}
									isFetchingNextPage={isFetchingNextPage}
								/>
							)}
						</>
					)}
				</ProjectChatsSection>
			)}
		</ProjectChatsFrame>
	);
};
