import { cn } from "cn";
import { PanelRightIcon } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useOutletContext } from "react-router";
import type { AgentsPageOutletContext } from "../../AgentsPageLayout";
import { AGENTS_MAIN_PANEL_MIN_WIDTH } from "../ChatsSidebar/sidebarWidth";
import { useEmbedContext } from "../EmbedContext";
import { TopBarActionButton } from "../TopBarActionButton";

export const RIGHT_PANEL_OPEN_KEY = "agents.right-panel-open";
export const RIGHT_PANEL_WIDTH_KEY = "agents.right-panel-width";

const MIN_WIDTH = 360;
const MAX_WIDTH_RATIO = 0.7;
const DEFAULT_WIDTH = 480;

const SNAP_THRESHOLD = 80;
const RIGHT_PANEL_SIDE_BY_SIDE_BREAKPOINT_WIDTH = 1024;

function getMaxWidth(): number {
	return Math.max(MIN_WIDTH, Math.floor(window.innerWidth * MAX_WIDTH_RATIO));
}

function getChatMinWidth(parent: HTMLElement): number {
	const rawChatMinWidth = getComputedStyle(parent).getPropertyValue(
		"--agents-chat-panel-min-width",
	);
	const chatMinWidth = Number.parseFloat(rawChatMinWidth);
	return Number.isFinite(chatMinWidth) && chatMinWidth > 0
		? chatMinWidth
		: AGENTS_MAIN_PANEL_MIN_WIDTH;
}

function getSideBySideMaxWidth(panel: HTMLElement | null): number {
	const parent = panel?.parentElement;
	if (!parent || innerWidth < RIGHT_PANEL_SIDE_BY_SIDE_BREAKPOINT_WIDTH) {
		return getMaxWidth();
	}

	return Math.min(
		getMaxWidth(),
		Math.max(MIN_WIDTH, parent.clientWidth - getChatMinWidth(parent)),
	);
}

function loadPersistedWidth(): number {
	const stored = localStorage.getItem(RIGHT_PANEL_WIDTH_KEY);
	if (!stored) {
		return DEFAULT_WIDTH;
	}
	const parsed = Number.parseInt(stored, 10);
	if (Number.isNaN(parsed) || parsed < MIN_WIDTH) {
		return DEFAULT_WIDTH;
	}
	return parsed;
}

type RightPanelToggleProps = {
	isOpen: boolean;
	onToggle: () => void;
	/**
	 * Shared by the toggle in the chat top bar and the toggle in the panel,
	 * which replace each other. Holds the pressed toggle when it had focus,
	 * so the toggle that replaces it takes the focus over.
	 */
	focusHandoffRef?: React.RefObject<HTMLButtonElement | null>;
};

/**
 * Shows and hides the right panel. The chat top bar renders it while the
 * panel is closed and the panel's tab bar while it is open, at the same
 * place on the screen. An embedded chat has none.
 */
export const RightPanelToggle: React.FC<RightPanelToggleProps> = ({
	isOpen,
	onToggle,
	focusHandoffRef,
}) => {
	const { isEmbedded } = useEmbedContext();
	if (isEmbedded) {
		return null;
	}
	return (
		<TopBarActionButton
			ref={(button) => {
				const pressed = focusHandoffRef?.current;
				if (focusHandoffRef && button && pressed && pressed !== button) {
					focusHandoffRef.current = null;
					button.focus();
				}
			}}
			onClick={(event) => {
				if (focusHandoffRef) {
					focusHandoffRef.current =
						event.currentTarget === document.activeElement
							? event.currentTarget
							: null;
				}
				onToggle();
			}}
			aria-label="Toggle panel"
			aria-expanded={isOpen}
		>
			<PanelRightIcon />
		</TopBarActionButton>
	);
};

type RightPanelProps = {
	contentRef?: React.Ref<HTMLDivElement>;
	onFocusCapture?: React.FocusEventHandler<HTMLDivElement>;
	isOpen: boolean;
	isExpanded: boolean;
	onToggleExpanded: () => void;
	onClose: () => void;
	/** Fires during drag with the live visual expanded state, and
	 * null when the drag ends so the parent falls back to the
	 * committed isExpanded prop. */
	onVisualExpandedChange?: (visualExpanded: boolean | null) => void;
	children: React.ReactNode;
};

/**
 * Encapsulates all drag/resize logic for the right panel:
 * refs, pointer handlers, snap state, and visual state
 * derivation.
 */
function useResizableDrag({
	isExpanded,
	width,
	setWidth,
	isOpen,
	onSnapCommit,
	onVisualExpandedChange,
	isSidebarCollapsed,
	onToggleSidebarCollapsed,
	getPanelMaxWidth,
}: {
	isExpanded: boolean;
	width: number;
	setWidth: React.Dispatch<React.SetStateAction<number>>;
	isOpen: boolean;
	onSnapCommit: (snap: "normal" | "expanded" | "closed") => void;
	onVisualExpandedChange?: (visualExpanded: boolean | null) => void;
	isSidebarCollapsed?: boolean;
	onToggleSidebarCollapsed?: () => void;
	getPanelMaxWidth: () => number;
}) {
	const isDragging = useRef(false);
	const activePointerId = useRef<number | null>(null);
	const startX = useRef(0);
	const startWidth = useRef(0);
	const sidebarCollapsedByDrag = useRef(false);
	// Track snap state during a drag. This is state (not a ref) so
	// the panel visually updates as the user drags across thresholds.
	// The ref mirrors it for the terminal handlers: a pointerup can
	// arrive before the state update from the last pointermove has
	// rendered, and the commit must use the zone the pointer ended in.
	const [dragSnap, setDragSnap] = useState<
		"normal" | "expanded" | "closed" | null
	>(null);
	const snapRef = useRef<"normal" | "expanded" | "closed" | null>(null);

	const handlePointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
		if (isDragging.current || e.button !== 0 || !e.isPrimary) {
			return;
		}
		e.preventDefault();
		isDragging.current = true;
		activePointerId.current = e.pointerId;
		snapRef.current = null;
		setDragSnap(null);
		sidebarCollapsedByDrag.current = false;
		startX.current = e.clientX;
		const panel = e.currentTarget.closest("[data-testid='agents-right-panel']");
		startWidth.current = panel?.getBoundingClientRect().width ?? width;
		e.currentTarget.setPointerCapture(e.pointerId);
	};

	const handlePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
		if (!isDragging.current || e.pointerId !== activePointerId.current) {
			return;
		}
		const delta = startX.current - e.clientX;
		const raw = startWidth.current + delta;
		const maxWidth = getPanelMaxWidth();

		// Collapse/uncollapse the sidebar live when the pointer
		// reaches the left edge of the viewport.
		if (e.clientX < SNAP_THRESHOLD && !sidebarCollapsedByDrag.current) {
			if (!isSidebarCollapsed && onToggleSidebarCollapsed) {
				onToggleSidebarCollapsed();
				sidebarCollapsedByDrag.current = true;
			}
		} else if (e.clientX >= SNAP_THRESHOLD && sidebarCollapsedByDrag.current) {
			if (onToggleSidebarCollapsed) {
				onToggleSidebarCollapsed();
				sidebarCollapsedByDrag.current = false;
			}
		}

		let nextSnap: "normal" | "expanded" | "closed";
		if (raw > maxWidth + SNAP_THRESHOLD) {
			nextSnap = "expanded";
		} else if (raw < MIN_WIDTH - SNAP_THRESHOLD) {
			nextSnap = "closed";
		} else {
			nextSnap = "normal";
			setWidth(Math.min(maxWidth, Math.max(MIN_WIDTH, raw)));
		}
		snapRef.current = nextSnap;
		setDragSnap(nextSnap);

		// Notify parent of the live visual expanded state so
		// sibling content reacts during the drag.
		const nextVisualExpanded =
			nextSnap === "expanded" ||
			(nextSnap !== "normal" && nextSnap !== "closed" && isExpanded);
		onVisualExpandedChange?.(nextVisualExpanded);
	};

	// Ends the drag for the active pointer. A pointerup commits the snap
	// the pointer ended in; pointercancel and lostpointercapture clear the
	// drag override without committing and keep the live width. A normal
	// release also fires lostpointercapture, which the isDragging guard
	// turns into a no-op.
	const finishDrag = (
		e: React.PointerEvent<HTMLDivElement>,
		{ commit }: { commit: boolean },
	) => {
		if (!isDragging.current || e.pointerId !== activePointerId.current) {
			return;
		}
		const snap = snapRef.current;
		isDragging.current = false;
		activePointerId.current = null;
		snapRef.current = null;
		setDragSnap(null);
		if (e.currentTarget.hasPointerCapture(e.pointerId)) {
			e.currentTarget.releasePointerCapture(e.pointerId);
		}

		// Clear the drag override so parent falls back to its
		// own committed expanded state.
		onVisualExpandedChange?.(null);

		if (!commit) {
			if (
				sidebarCollapsedByDrag.current &&
				isSidebarCollapsed &&
				onToggleSidebarCollapsed
			) {
				onToggleSidebarCollapsed();
			}
			sidebarCollapsedByDrag.current = false;
			return;
		}
		if (snap) {
			onSnapCommit(snap);
		}
	};

	const handlePointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
		finishDrag(e, { commit: true });
	};

	const handlePointerAbort = (e: React.PointerEvent<HTMLDivElement>) => {
		finishDrag(e, { commit: false });
	};

	// Derive visual state: during a drag the snap overrides the
	// committed parent state so the panel reacts live.
	const visualExpanded =
		dragSnap === "expanded" ||
		(dragSnap !== "normal" && dragSnap !== "closed" && isExpanded);
	const visualOpen =
		dragSnap !== "closed" &&
		(dragSnap === "expanded" || dragSnap === "normal" || isOpen);

	return {
		visualExpanded,
		visualOpen,
		handlePointerDown,
		handlePointerMove,
		handlePointerUp,
		handlePointerAbort,
	};
}

export const RightPanel = ({
	contentRef,
	onFocusCapture,
	isOpen,
	isExpanded,
	onToggleExpanded,
	onClose,
	onVisualExpandedChange,
	children,
}: RightPanelProps) => {
	const { isSidebarCollapsed, onToggleSidebarCollapsed } =
		useOutletContext<AgentsPageOutletContext | undefined>() ?? {};
	const [width, setWidth] = useState(loadPersistedWidth);
	const panelRef = useRef<HTMLDivElement>(null);

	const handleSnapCommit = (snap: "normal" | "expanded" | "closed") => {
		if (snap === "expanded" && !isExpanded) {
			onToggleExpanded();
		} else if (snap === "closed") {
			setWidth(DEFAULT_WIDTH);
			if (isExpanded) {
				onToggleExpanded();
			}
			onClose();
		} else if (snap === "normal" && isExpanded) {
			onToggleExpanded();
		}
	};

	const {
		visualExpanded,
		visualOpen,
		handlePointerDown,
		handlePointerMove,
		handlePointerUp,
		handlePointerAbort,
	} = useResizableDrag({
		isExpanded,
		width,
		setWidth,
		isOpen,
		onSnapCommit: handleSnapCommit,
		onVisualExpandedChange,
		isSidebarCollapsed,
		onToggleSidebarCollapsed,
		getPanelMaxWidth: () => getSideBySideMaxWidth(panelRef.current),
	});

	useEffect(() => {
		localStorage.setItem(RIGHT_PANEL_WIDTH_KEY, String(width));
	}, [width]);

	useEffect(() => {
		if (
			!visualOpen ||
			visualExpanded ||
			isSidebarCollapsed ||
			!onToggleSidebarCollapsed
		) {
			return;
		}

		const parent = panelRef.current?.parentElement;
		if (!parent) {
			return;
		}

		let frame = 0;
		let collapseRequested = false;
		const maybeCollapseSidebar = () => {
			cancelAnimationFrame(frame);
			frame = requestAnimationFrame(() => {
				if (
					collapseRequested ||
					innerWidth < RIGHT_PANEL_SIDE_BY_SIDE_BREAKPOINT_WIDTH
				) {
					return;
				}

				const requiredMainWidth = getChatMinWidth(parent) + MIN_WIDTH;

				if (parent.clientWidth >= requiredMainWidth) {
					return;
				}

				collapseRequested = true;
				onToggleSidebarCollapsed();
			});
		};

		maybeCollapseSidebar();
		const resizeObserver = new ResizeObserver(maybeCollapseSidebar);
		resizeObserver.observe(parent);
		addEventListener("resize", maybeCollapseSidebar);

		return () => {
			cancelAnimationFrame(frame);
			resizeObserver.disconnect();
			removeEventListener("resize", maybeCollapseSidebar);
		};
	}, [
		visualOpen,
		visualExpanded,
		isSidebarCollapsed,
		onToggleSidebarCollapsed,
	]);

	return (
		<div
			ref={panelRef}
			data-testid="agents-right-panel"
			style={{ "--panel-width": `${width}px` }}
			className={cn(
				visualExpanded
					? "absolute inset-0 z-30 flex flex-col"
					: visualOpen
						? "fixed inset-0 z-30 flex flex-col bg-surface-primary lg:relative lg:inset-auto lg:z-auto lg:h-full lg:min-h-0 lg:min-w-0 lg:overflow-hidden lg:border-l lg:w-[min(var(--panel-width),max(0px,calc(100%-var(--agents-chat-panel-min-width,0px))))] lg:max-w-[70vw]"
						: "relative min-h-0 min-w-0 hidden",
			)}
		>
			{/* Drag handle (sm+, on the left edge of the panel) */}
			<div
				data-testid="agents-right-panel-resize-handle"
				onPointerDown={handlePointerDown}
				onPointerMove={handlePointerMove}
				onPointerUp={handlePointerUp}
				onPointerCancel={handlePointerAbort}
				onLostPointerCapture={handlePointerAbort}
				className={cn(
					"absolute top-0 left-0 z-20 hidden h-full w-1 touch-none cursor-col-resize select-none transition-colors hover:bg-content-link lg:block",
					visualExpanded && "-left-1",
				)}
			/>
			<div
				ref={contentRef}
				onFocusCapture={onFocusCapture}
				className="flex min-h-0 flex-1 flex-col"
			>
				{children}
			</div>
		</div>
	);
};
