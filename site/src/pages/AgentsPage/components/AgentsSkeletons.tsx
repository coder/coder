import { cn } from "cn";
import { useState } from "react";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { chatWidthClass, useChatFullWidth } from "../hooks/useChatFullWidth";
import { useChatOverview } from "../hooks/useChatOverview";
import {
	ChatOverviewCardLoadingRows,
	ChatOverviewCardRegion,
	ChatOverviewCardShell,
	chatOverviewCardPositionClassName,
	chatOverviewReserveClassName,
} from "./ChatOverviewCardShell";
import { loadPersistedLeftSidebarWidth } from "./ChatsSidebar/sidebarWidth";
import {
	RIGHT_PANEL_OPEN_KEY,
	RIGHT_PANEL_WIDTH_KEY,
} from "./RightPanel/RightPanel";

const DEFAULT_PANEL_WIDTH = 480;
const MIN_PANEL_WIDTH = 360;

/** Read persisted right-panel state for use in static skeletons. */
function getRightPanelState(): { open: boolean; width: number } {
	const open = localStorage.getItem(RIGHT_PANEL_OPEN_KEY) === "true";
	const stored = localStorage.getItem(RIGHT_PANEL_WIDTH_KEY);
	let width = DEFAULT_PANEL_WIDTH;
	if (stored) {
		const parsed = Number.parseInt(stored, 10);
		if (!Number.isNaN(parsed) && parsed >= MIN_PANEL_WIDTH) {
			width = parsed;
		}
	}
	return { open, width };
}

/**
 * Skeleton shown while the AgentsPageLayout chunk is loading. Mimics the
 * sidebar + empty main area layout so the user sees structure
 * immediately instead of a fullscreen spinner.
 */
export const AgentsPageLayoutSkeleton: React.FC = () => {
	const [leftSidebarWidth] = useState(() => loadPersistedLeftSidebarWidth());

	return (
		<div className="flex h-full min-h-0 flex-col overflow-hidden bg-surface-primary sm:flex-row">
			<div
				style={{
					"--agents-left-sidebar-width": `${leftSidebarWidth}px`,
				}}
				className="order-2 sm:order-0 flex-1 min-h-0 border-t sm:flex-none sm:border-t-0 sm:h-full sm:w-(--agents-left-sidebar-width) sm:min-w-60 sm:max-w-[min(520px,50vw)] sm:min-h-0 sm:border-b-0"
			>
				<div className="relative flex size-full min-h-0 md:border-r overflow-hidden">
					<div className="absolute inset-0 flex flex-col">
						<div className="hidden border-b px-2 pb-3 pt-1.5 sm:block">
							<div className="mb-2.5 flex items-center justify-between">
								<Skeleton className="size-6 rounded" />
								<div className="flex items-center gap-0.5 -mr-1.5">
									<Skeleton className="size-7 rounded" />
									<Skeleton className="size-7 rounded" />
									<Skeleton className="size-7 rounded" />
								</div>
							</div>
							<Skeleton className="h-9 w-full rounded-md" />
						</div>
						<div className="flex flex-col gap-2 px-2 py-3">
							<Skeleton className="ml-2.5 h-3.5 w-16" />
							<div className="flex flex-col gap-0.5">
								{Array.from({ length: 6 }, (_, i) => (
									<div
										key={i}
										className="flex items-start gap-2 rounded-md px-2 py-1"
									>
										<Skeleton className="mt-0.5 size-5 shrink-0 rounded-md" />
										<div className="min-w-0 flex-1 space-y-1.5">
											<Skeleton
												className="h-3.5"
												style={{ width: `${55 + ((i * 17) % 35)}%` }}
											/>
											<Skeleton className="h-3 w-20" />
										</div>
									</div>
								))}
							</div>
						</div>
					</div>
				</div>
			</div>
			<div className="flex min-h-0 min-w-0 flex-1 flex-col bg-surface-primary order-1 sm:order-0" />
		</div>
	);
};

/**
 * Skeleton placeholder for a chat conversation: two user message
 * bubbles interleaved with assistant response lines.
 */
export const ChatConversationSkeleton: React.FC = () => (
	<div className="flex flex-col gap-3">
		{/* User message bubble (right-aligned) */}
		<div className="flex w-full justify-end">
			<Skeleton className="h-10 w-2/3 rounded-lg" />
		</div>
		{/* Assistant response lines (left-aligned) */}
		<div className="space-y-3">
			<Skeleton className="h-4 w-full" />
			<Skeleton className="h-4 w-5/6" />
			<Skeleton className="h-4 w-4/6" />
		</div>
		{/* Second user message bubble */}
		<div className="mt-3 flex w-full justify-end">
			<Skeleton className="h-10 w-1/2 rounded-lg" />
		</div>
		{/* Second assistant response */}
		<div className="space-y-3">
			<Skeleton className="h-4 w-full" />
			<Skeleton className="h-4 w-5/6" />
			<Skeleton className="h-4 w-4/6" />
			<Skeleton className="h-4 w-full" />
			<Skeleton className="h-4 w-3/5" />
		</div>
	</div>
);

/**
 * Skeleton placeholder for the right sidebar panel: a tab bar and
 * a few content lines. `toggle` stands where the loaded panel shows its
 * `RightPanelToggle`.
 */
export const RightPanelSkeleton: React.FC<{ toggle: React.ReactNode }> = ({
	toggle,
}) => (
	<div className="flex h-full min-w-0 flex-col overflow-hidden bg-surface-primary">
		{/* Skeleton tab bar */}
		<div className="flex shrink-0 items-center gap-2 border-b py-1 pr-4 pl-3">
			<Skeleton className="h-6 w-12 rounded-md" />
			<div className="flex-1" />
			<div className="hidden lg:flex">{toggle}</div>
		</div>
		{/* Skeleton panel content */}
		<div className="space-y-4 p-4">
			<Skeleton className="h-4 w-32" />
			<Skeleton className="h-3 w-full" />
			<Skeleton className="h-3 w-3/4" />
		</div>
	</div>
);

export const ChatOverviewCardSkeleton: React.FC<{
	ref?: React.Ref<HTMLElement>;
	id?: string;
}> = ({ ref, id }) => (
	<ChatOverviewCardShell
		ref={ref}
		id={id}
		isLoading
		className={chatOverviewCardPositionClassName}
	>
		<ChatOverviewCardLoadingRows />
	</ChatOverviewCardShell>
);

/**
 * Skeleton placeholder for the chat input area. Matches the layout of
 * the real AgentChatInput so the transition from Suspense fallback to
 * the loaded component doesn't cause a vertical layout shift.
 */
const ChatInputSkeleton: React.FC<{ fullWidth: boolean }> = ({ fullWidth }) => (
	<div className="shrink-0 overflow-y-auto pl-4 pr-[calc(1rem+var(--chat-overview-reserve,0px))] scrollbar-gutter-stable scrollbar-thin">
		<div
			className={cn("mx-auto w-full pb-0 sm:pb-4", chatWidthClass(fullWidth))}
		>
			<div className="rounded-2xl bg-surface-secondary/45 p-1 shadow-xs">
				<div className="min-h-15 sm:min-h-24 px-3 py-2" />
				<div className="flex items-center justify-between gap-2 px-2.5 pb-1.5">
					<Skeleton className="h-6 w-24 rounded" />
					<Skeleton className="size-7 rounded-full" />
				</div>
			</div>
		</div>
	</div>
);

const panelToggleSkeleton = <Skeleton className="size-8 rounded-md" />;

/**
 * Skeleton shown while the AgentChatPage chunk is loading. Mimics a
 * top bar + chat conversation layout so the user sees navigable
 * structure during the brief Suspense fallback.
 */
export const AgentChatPageSkeleton: React.FC = () => {
	const rightPanel = getRightPanelState();
	const [chatFullWidth] = useChatFullWidth();
	// Nothing here opens the card on request, so it shows only docked.
	const { chatColumnRef, isOverviewCardDocked, isOverviewReserveNeeded } =
		useChatOverview();

	return (
		<div className="relative flex h-full min-h-0 min-w-0 flex-1">
			<div
				ref={chatColumnRef}
				className={cn(
					"relative flex h-full min-h-0 min-w-0 flex-1 flex-col",
					isOverviewReserveNeeded && chatOverviewReserveClassName,
				)}
			>
				<div className="flex shrink-0 items-center gap-2 px-4 py-1">
					<Skeleton className="size-7 rounded" />
					<Skeleton className="h-4 w-32" />
					<div className="flex-1" />
					<Skeleton className="size-8 rounded-md" />
					{!rightPanel.open && panelToggleSkeleton}
				</div>
				<ChatOverviewCardRegion>
					{isOverviewCardDocked && <ChatOverviewCardSkeleton />}
					<div className="flex min-h-0 flex-1 flex-col overflow-hidden pr-[var(--chat-overview-reserve,0px)] scrollbar-gutter-stable scrollbar-thin">
						<div className="px-4">
							<div
								className={cn(
									"mx-auto w-full py-6",
									chatWidthClass(chatFullWidth),
								)}
							>
								<ChatConversationSkeleton />
							</div>
						</div>
					</div>
					<ChatInputSkeleton fullWidth={chatFullWidth} />
				</ChatOverviewCardRegion>
			</div>
			{rightPanel.open && (
				<div
					style={{
						"--panel-width": `${rightPanel.width}px`,
					}}
					className="relative flex h-full w-screen min-w-0 flex-col border-l sm:w-(--panel-width) sm:min-w-90 sm:max-w-[70vw]"
				>
					<RightPanelSkeleton toggle={panelToggleSkeleton} />
				</div>
			)}
		</div>
	);
};
