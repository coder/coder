import { cn } from "cn";
import { useRef, useState } from "react";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";

type ChatListScrollAreaProps = {
	readonly children: React.ReactNode;
};

/**
 * Fades both edges on mobile. On desktop, fades only the top edge once rows
 * scroll under the nav.
 */
export const ChatListScrollArea: React.FC<ChatListScrollAreaProps> = ({
	children,
}) => {
	const viewportRef = useRef<HTMLDivElement | null>(null);
	const [isScrolled, setIsScrolled] = useState(false);

	return (
		<ScrollArea
			className="min-h-0 flex-1 [&_[data-radix-scroll-area-viewport]>div]:block!"
			scrollBarClassName="w-1.5"
			// The default 24px hit-target extends ~18px left of this narrow
			// scrollbar, onto the row controls (actions menu, timestamp,
			// indicators). Disable it so those controls stay clickable.
			scrollThumbClassName="before:hidden"
			viewportRef={viewportRef}
			// Scroll events do not bubble, so listen in the capture phase
			// and ignore scrolls from nested scrollers.
			onScrollCapture={(event) => {
				const viewport = viewportRef.current;
				if (viewport && event.target === viewport) {
					setIsScrolled(viewport.scrollTop > 0);
				}
			}}
			viewportClassName={cn(
				"mask-[linear-gradient(to_bottom,transparent_0,black_20px,black_calc(100%-20px),transparent_100%)]",
				"[-webkit-mask-image:linear-gradient(to_bottom,transparent_0,black_20px,black_calc(100%-20px),transparent_100%)]",
				isScrolled
					? "sm:mask-[linear-gradient(to_bottom,transparent_0,black_12px)] sm:[-webkit-mask-image:linear-gradient(to_bottom,transparent_0,black_12px)]"
					: "sm:mask-none sm:[-webkit-mask-image:none]",
			)}
		>
			{children}
		</ScrollArea>
	);
};
