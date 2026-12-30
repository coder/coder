import { cn } from "cn";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import {
	ContextMenu,
	ContextMenuContent,
	ContextMenuItem,
	ContextMenuTrigger,
} from "#/components/ContextMenu/ContextMenu";
import {
	clampLeftSidebarWidth,
	getLeftSidebarMaxWidth,
	LEFT_SIDEBAR_DEFAULT_WIDTH,
	LEFT_SIDEBAR_KEYBOARD_RESIZE_STEP,
	LEFT_SIDEBAR_MENU_RESIZE_STEP,
	LEFT_SIDEBAR_MIN_WIDTH,
	loadPersistedLeftSidebarWidth,
	persistLeftSidebarWidth,
} from "./sidebarWidth";

type ResizableChatsSidebarFrameProps = {
	children: React.ReactNode;
	className?: string;
	mobileChatList?: boolean;
};

export const ResizableChatsSidebarFrame = ({
	children,
	className,
	mobileChatList = false,
}: ResizableChatsSidebarFrameProps) => {
	const [width, setWidth] = useState(loadPersistedLeftSidebarWidth);
	const maxWidth = getLeftSidebarMaxWidth();
	const isDragging = useRef(false);
	const activePointerId = useRef<number | null>(null);
	const startX = useRef(0);
	const startWidth = useRef(0);

	const setVisualWidth = (nextWidth: number): number => {
		const clampedWidth = clampLeftSidebarWidth(nextWidth);
		setWidth(clampedWidth);
		return clampedWidth;
	};

	const setUserWidth = (nextWidth: number) => {
		const clampedWidth = setVisualWidth(nextWidth);
		persistLeftSidebarWidth(clampedWidth);
	};

	const handleResize = useEffectEvent(() => {
		const clampedWidth = clampLeftSidebarWidth(width);
		setVisualWidth(clampedWidth);
	});

	useEffect(() => {
		globalThis.addEventListener("resize", handleResize);
		return () => globalThis.removeEventListener("resize", handleResize);
	}, []);

	const handlePointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
		// Only a primary left-button pointer starts a drag; a second pointer
		// cannot take over one that is already in progress.
		if (isDragging.current || e.button !== 0 || !e.isPrimary) {
			return;
		}
		// Touch and pen need no preventDefault (the handle is touch-none), and
		// it would cancel the long-press that opens the width menu.
		if (e.pointerType === "mouse") {
			e.preventDefault();
		}
		isDragging.current = true;
		activePointerId.current = e.pointerId;
		startX.current = e.clientX;
		startWidth.current = width;
		e.currentTarget.setPointerCapture?.(e.pointerId);
	};

	const handlePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
		if (!isDragging.current || e.pointerId !== activePointerId.current) {
			return;
		}

		const rawWidth = startWidth.current + (e.clientX - startX.current);
		setUserWidth(rawWidth);
	};

	// Ends the drag on pointerup, pointercancel, and lostpointercapture. The
	// last two fire without pointerup when the browser claims the gesture or
	// capture is lost (window deactivation, context menu), so all three must
	// reset the drag state.
	const handlePointerEnd = (e: React.PointerEvent<HTMLDivElement>) => {
		if (!isDragging.current || e.pointerId !== activePointerId.current) {
			return;
		}

		isDragging.current = false;
		activePointerId.current = null;
		if (e.currentTarget.hasPointerCapture?.(e.pointerId)) {
			e.currentTarget.releasePointerCapture?.(e.pointerId);
		}
	};

	const handleKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
		switch (e.key) {
			case "ArrowLeft":
				e.preventDefault();
				setUserWidth(width - LEFT_SIDEBAR_KEYBOARD_RESIZE_STEP);
				break;
			case "ArrowRight":
				e.preventDefault();
				setUserWidth(width + LEFT_SIDEBAR_KEYBOARD_RESIZE_STEP);
				break;
			case "Home":
				e.preventDefault();
				setUserWidth(LEFT_SIDEBAR_MIN_WIDTH);
				break;
			case "End":
				e.preventDefault();
				setUserWidth(getLeftSidebarMaxWidth());
				break;
		}
	};

	return (
		<div
			data-testid="agents-sidebar-panel"
			data-mobile-chat-list={mobileChatList}
			style={{
				"--agents-left-sidebar-width": `${width}px`,
				"--agents-left-sidebar-min-width": `${LEFT_SIDEBAR_MIN_WIDTH}px`,
				"--agents-left-sidebar-max-width": `${maxWidth}px`,
			}}
			className={cn(
				className,
				"relative sm:w-(--agents-left-sidebar-width) sm:min-w-(--agents-left-sidebar-min-width) sm:max-w-(--agents-left-sidebar-max-width)",
				"data-[mobile-chat-list=true]:min-h-0 sm:data-[mobile-chat-list=true]:min-h-60",
			)}
		>
			{children}
			{/* The menu is the single-pointer alternative to dragging (WCAG 2.5.7). */}
			<ContextMenu
				onOpenChange={(open) => {
					// A held touch opens the menu mid-drag; stop resizing under it.
					if (open) {
						isDragging.current = false;
						activePointerId.current = null;
					}
				}}
			>
				<ContextMenuTrigger asChild>
					<div
						role="separator"
						aria-orientation="vertical"
						aria-label="Resize agents sidebar"
						aria-valuemin={LEFT_SIDEBAR_MIN_WIDTH}
						aria-valuemax={maxWidth}
						aria-valuenow={width}
						tabIndex={0}
						data-testid="agents-sidebar-resize-handle"
						onPointerDown={handlePointerDown}
						onPointerMove={handlePointerMove}
						onPointerUp={handlePointerEnd}
						onPointerCancel={handlePointerEnd}
						onLostPointerCapture={handlePointerEnd}
						onKeyDown={handleKeyDown}
						// The hit area stays clear of the sidebar row controls and the main
						// panel's padding (WCAG 2.5.8). The line redraws the sidebar border
						// at 3:1 contrast (WCAG 1.4.11).
						className={cn(
							"absolute top-0 -right-4 z-20 hidden h-full w-6 touch-none cursor-col-resize select-none focus-visible:outline-hidden sm:block",
							"before:absolute before:inset-y-0 before:right-4 before:w-px before:bg-[#94949C] before:transition-colors dark:before:bg-[#5D5D65]",
							"hover:before:w-0.5 hover:before:bg-content-link focus-visible:before:w-0.5 focus-visible:before:bg-content-link",
						)}
					/>
				</ContextMenuTrigger>
				<ContextMenuContent aria-label="Sidebar width">
					<ContextMenuItem
						disabled={width <= LEFT_SIDEBAR_MIN_WIDTH}
						onSelect={() => setUserWidth(width - LEFT_SIDEBAR_MENU_RESIZE_STEP)}
					>
						Decrease width
					</ContextMenuItem>
					<ContextMenuItem
						disabled={width >= maxWidth}
						onSelect={() => setUserWidth(width + LEFT_SIDEBAR_MENU_RESIZE_STEP)}
					>
						Increase width
					</ContextMenuItem>
					<ContextMenuItem
						onSelect={() => setUserWidth(LEFT_SIDEBAR_DEFAULT_WIDTH)}
					>
						Reset width
					</ContextMenuItem>
				</ContextMenuContent>
			</ContextMenu>
		</div>
	);
};
