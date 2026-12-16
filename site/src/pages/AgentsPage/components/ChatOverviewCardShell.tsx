import { cn } from "cn";
import { useId } from "react";
import { Skeleton } from "#/components/Skeleton/Skeleton";

const OVERVIEW_CARD_MAX_HEIGHT = "36rem";
const OVERVIEW_CARD_VIEWPORT_MAX_HEIGHT = "calc(100vh - 6rem)";

// React capture follows the card's portals, which DOM containment misses.
const pointerDownCards = new WeakMap<PointerEvent, HTMLElement>();

/** The overview that received this press, including its menus and dialogs. */
export const getPointerDownCard = (event: PointerEvent) =>
	pointerDownCards.get(event);

/**
 * The narrowest chat column that docks the card beside the transcript. A
 * narrower one shows the card on top of the transcript, and only on request.
 */
export const CHAT_OVERVIEW_DOCKED_MIN_WIDTH_REM = 72;

/**
 * From this chat column width, the centered transcript clears a docked card
 * without `chatOverviewReserveClassName`.
 */
export const CHAT_OVERVIEW_CLEAR_MIN_WIDTH_REM = 89.5;

/** Places the card below the chat top bar, at the chat's right edge. */
export const chatOverviewCardPositionClassName =
	"absolute top-full right-4 z-20 mt-2";

/**
 * Sets `--chat-overview-reserve`, the right padding the transcript and
 * composer leave so a docked card does not cover them.
 */
export const chatOverviewReserveClassName =
	"[--chat-overview-reserve:20.75rem]";

type ChatOverviewCardShellProps = React.PropsWithChildren<{
	ref?: React.Ref<HTMLElement>;
	id?: string;
	isLoading: boolean;
	className?: string;
}>;

/**
 * The overview card's frame and heading. It has no chat dependencies, so the
 * route skeleton, which the router imports eagerly, can render it too.
 */
export const ChatOverviewCardShell: React.FC<ChatOverviewCardShellProps> = ({
	ref,
	id,
	isLoading,
	className,
	children,
}) => {
	const headingId = useId();
	return (
		<aside
			ref={ref}
			id={id}
			onPointerDownCapture={(event) => {
				pointerDownCards.set(event.nativeEvent, event.currentTarget);
			}}
			aria-labelledby={headingId}
			aria-busy={isLoading}
			className={cn(
				"flex w-75 flex-col overflow-y-auto rounded-lg border border-solid border-border bg-surface-secondary text-sm shadow-md",
				className,
			)}
			style={{
				maxHeight: `min(${OVERVIEW_CARD_MAX_HEIGHT}, ${OVERVIEW_CARD_VIEWPORT_MAX_HEIGHT})`,
			}}
		>
			<h2 id={headingId} className="sr-only">
				Overview
			</h2>
			{/* The dividers start here, so the hidden heading does not put one
			    above the first part of the card. */}
			<div className="flex flex-col divide-y divide-solid divide-border">
				{children}
			</div>
		</aside>
	);
};

/** Placeholder rows while the card has no data to show yet. */
export const ChatOverviewCardLoadingRows: React.FC = () => (
	<div role="status" className="flex flex-col gap-2 px-3 py-2">
		<span className="sr-only">Loading overview</span>
		{[0, 1, 2].map((row) => (
			// The default skeleton color is the card's own.
			<div key={row} aria-hidden className="flex items-center gap-2">
				<Skeleton
					variant="circular"
					className="size-4 shrink-0 bg-surface-primary"
				/>
				<Skeleton variant="text" className="flex-1 bg-surface-primary" />
			</div>
		))}
	</div>
);
