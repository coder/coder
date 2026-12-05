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
 * timer.
 */
export const MessageClockProvider: React.FC<MessageClockProviderProps> = ({
	now,
	children,
}) => {
	const tickingNow = useTime(() => Date.now(), {
		interval: 30_000,
		disabled: now !== undefined,
	});

	return (
		<MessageClockContext
			value={{ now: now ?? tickingNow, isPinned: now !== undefined }}
		>
			{children}
		</MessageClockContext>
	);
};

type MessageTimestampProps = {
	createdAt: string;
	/**
	 * When false, the time shows on hover or keyboard focus within the nearest
	 * `group/time` ancestor, and always on devices that cannot hover. While
	 * hidden it is out of the tab order and the accessibility tree.
	 */
	alwaysVisible: boolean;
	className?: string;
};

/** A message's relative time, with the full date and time in a tooltip. */
export const MessageTimestamp: React.FC<MessageTimestampProps> = ({
	createdAt,
	alwaysVisible,
	className,
}) => {
	const clock = useContext(MessageClockContext);
	const fullDateTime = formatDateTime(createdAt, DATE_FORMAT.FULL_DATETIME);

	return (
		<Tooltip>
			{/* A button so keyboard users can focus it to read the full time. */}
			<TooltipTrigger
				type="button"
				// A ticking clock makes the text depend on when Pixel captures it.
				data-pixel={clock?.isPinned ? undefined : "ignore"}
				className={cn(
					// The fixed width keeps Copy, and the Pixel mask, in place
					// whatever the time reads.
					"w-7 shrink-0 cursor-default rounded-sm text-left text-xs tabular-nums text-content-secondary",
					"focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-content-link",
					!alwaysVisible && [
						"invisible group-hover/time:visible group-has-focus-visible/time:visible [@media(hover:none)]:visible",
						// Hiding lags, so Tab from Copy can land here: the browser
						// skips a stop that is already hidden when Copy loses focus.
						"transition-[visibility] duration-150",
					],
					className,
				)}
			>
				<time dateTime={createdAt}>
					{shortRelativeTime(createdAt, clock?.now)}
					<span className="sr-only">, {fullDateTime}</span>
				</time>
			</TooltipTrigger>
			<TooltipContent side="bottom">{fullDateTime}</TooltipContent>
		</Tooltip>
	);
};
