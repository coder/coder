import { useState, useSyncExternalStore } from "react";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";

type ScrollEndStore = {
	readonly getSnapshot: () => boolean;
	readonly subscribe: (listener: () => void) => () => void;
	readonly setViewport: (viewport: HTMLDivElement | null) => void;
};

type MobileChatListScrollAreaProps = {
	readonly active: boolean;
	readonly children: React.ReactNode;
	readonly overlay?: React.ReactNode;
	readonly viewportClassName?: string;
};

const createScrollEndStore = (): ScrollEndStore => {
	let viewport: HTMLDivElement | null = null;
	let isAtEnd = true;
	let resizeObserver: ResizeObserver | undefined;
	const listeners = new Set<() => void>();
	const update = () => {
		if (!viewport) {
			return;
		}
		const nextIsAtEnd =
			viewport.scrollTop + viewport.clientHeight >= viewport.scrollHeight - 1;
		if (nextIsAtEnd === isAtEnd) {
			return;
		}
		isAtEnd = nextIsAtEnd;
		for (const listener of listeners) {
			listener();
		}
	};
	const startObserving = () => {
		if (!viewport || resizeObserver) {
			return;
		}
		viewport.addEventListener("scroll", update, { passive: true });
		resizeObserver = new ResizeObserver(update);
		resizeObserver.observe(viewport);
		if (viewport.firstElementChild) {
			resizeObserver.observe(viewport.firstElementChild);
		}
		update();
	};
	const stopObserving = () => {
		viewport?.removeEventListener("scroll", update);
		resizeObserver?.disconnect();
		resizeObserver = undefined;
	};

	return {
		getSnapshot: () => isAtEnd,
		subscribe: (listener) => {
			listeners.add(listener);
			startObserving();
			return () => {
				listeners.delete(listener);
				if (listeners.size === 0) {
					stopObserving();
				}
			};
		},
		setViewport: (nextViewport) => {
			if (viewport === nextViewport) {
				return;
			}
			stopObserving();
			viewport = nextViewport;
			if (listeners.size > 0) {
				startObserving();
			}
		},
	};
};

export const MobileChatListScrollArea: React.FC<
	MobileChatListScrollAreaProps
> = ({ active, children, overlay, viewportClassName }) => {
	const [scrollEndStore] = useState(createScrollEndStore);
	const isAtEnd = useSyncExternalStore(
		scrollEndStore.subscribe,
		scrollEndStore.getSnapshot,
	);

	return (
		<div className="relative flex min-h-0 flex-1 flex-col">
			<ScrollArea
				className="min-h-0 flex-1 [&_[data-radix-scroll-area-viewport]>div]:block!"
				// z-30 keeps the scrollbar above the sidebar resize handle's hit
				// area, which overlaps it.
				scrollBarClassName="z-30 w-1.5"
				// The default 24px hit-target extends ~18px left of this narrow
				// scrollbar, onto the row controls (actions menu, timestamp,
				// indicators). Disable it so those controls stay clickable.
				scrollThumbClassName="before:hidden"
				viewportAriaLabel="Chat list"
				viewportClassName={viewportClassName}
				viewportRef={active ? scrollEndStore.setViewport : undefined}
			>
				{children}
			</ScrollArea>
			{active && (
				<div
					aria-hidden="true"
					className="pointer-events-none absolute inset-x-0 top-0 z-10 h-5 bg-linear-to-b from-surface-primary to-transparent sm:hidden"
				/>
			)}
			{active && !isAtEnd && (
				<div
					aria-hidden="true"
					className="pointer-events-none absolute inset-x-0 bottom-0 z-10 h-[76px] bg-linear-to-b from-transparent to-surface-primary to-60% sm:hidden"
				/>
			)}
			{overlay}
		</div>
	);
};
