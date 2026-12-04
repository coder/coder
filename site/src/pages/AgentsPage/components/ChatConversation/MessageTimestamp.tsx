import { cn } from "cn";
import { createContext, useContext } from "react";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useTime } from "#/hooks/useTime";
import { DATE_FORMAT, formatDateTime, shortRelativeTime } from "#/utils/time";

type MessageClock = {
	now: number;
	/** A pinned clock never ticks, so what it renders is reproducible. */
	isPinned: boolean;
};

const MessageClockContext = createContext<MessageClock | undefined>(undefined);

type MessageClockProviderProps = {
	/** Pins the clock, so relative times do not depend on when they render. */
	now?: number;
	children: React.ReactNode;
};

/**
 * One clock for every timestamp below it, so a long transcript runs a single
 * timer. A pinned clock further up the tree wins, which lets a story pin the
 * time around a whole page.
 */
export const MessageClockProvider: React.FC<MessageClockProviderProps> = ({
	now,
	children,
}) => {
	const inherited = useContext(MessageClockContext);
	const pinnedNow = now ?? (inherited?.isPinned ? inherited.now : undefined);
	const tickingNow = useTime(() => Date.now(), {
		interval: 30_000,
		disabled: pinnedNow !== undefined,
	});

	return (
		<MessageClockContext
			value={{
				now: pinnedNow ?? tickingNow,
				isPinned: pinnedNow !== undefined,
			}}
		>
			{children}
		</MessageClockContext>
	);
};

type MessageTimestampProps = {
	createdAt: string;
	/**
	 * When false, the time shows on hover or keyboard focus within the nearest
	 * `group/time` ancestor, and always on devices that cannot hover.
	 */
	alwaysVisible: boolean;
	className?: string;
};

export const MessageTimestamp: React.FC<MessageTimestampProps> = ({
	createdAt,
	alwaysVisible,
	className,
}) => {
	const clock = useContext(MessageClockContext);
	const fullDateTime = formatDateTime(createdAt, DATE_FORMAT.FULL_DATETIME);

	return (
		<Tooltip>
			<TooltipTrigger asChild>
				<time
					dateTime={createdAt}
					// A ticking clock makes the text depend on when Pixel captures it.
					data-pixel={clock?.isPinned ? undefined : "ignore"}
					className={cn(
						// The fixed width keeps Copy, and the Pixel mask, in place
						// whatever the time reads.
						"w-7 shrink-0 text-xs tabular-nums text-content-secondary",
						!alwaysVisible &&
							"opacity-0 transition-opacity group-hover/time:opacity-100 group-has-focus-visible/time:opacity-100 [@media(hover:none)]:opacity-100",
						className,
					)}
				>
					<span aria-hidden="true">
						{shortRelativeTime(createdAt, clock?.now)}
					</span>
					<span className="sr-only">{fullDateTime}</span>
				</time>
			</TooltipTrigger>
			<TooltipContent side="bottom">{fullDateTime}</TooltipContent>
		</Tooltip>
	);
};
