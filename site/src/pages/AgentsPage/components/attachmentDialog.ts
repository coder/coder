import { flushSync } from "react-dom";
import { returnFocusTo } from "./useDialogFocusReturn";

const scrollsHorizontally = (element: Element) => {
	const { overflowX } = getComputedStyle(element);
	return (
		(overflowX === "auto" || overflowX === "scroll") &&
		element.scrollWidth > element.clientWidth
	);
};

/**
 * Props for an attachment's preview dialog: closing returns focus to
 * `trigger`, and the left and right arrow keys open the previous or next
 * preview. The keys click the enabled `button[data-attachment-preview]` before
 * or after `trigger` in its closest `[data-attachment-group]`, so navigation
 * follows the list's order, filters, expiry and loading behavior.
 */
export const attachmentDialogProps = (
	trigger: HTMLButtonElement,
	onClose: () => void,
) => ({
	onClose,
	onCloseAutoFocus: (event: Event) => {
		// Radix restores focus asynchronously, possibly after the next dialog opens.
		if (document.activeElement?.closest('[role="dialog"]')) {
			event.preventDefault();
			return;
		}
		returnFocusTo(trigger)(event);
	},
	onKeyDown: (event: React.KeyboardEvent<HTMLDivElement>) => {
		if (
			(event.key !== "ArrowLeft" && event.key !== "ArrowRight") ||
			event.defaultPrevented ||
			event.altKey ||
			event.ctrlKey ||
			event.metaKey ||
			event.shiftKey
		) {
			return;
		}

		// A lightbox opened from this dialog is portaled out of it, but React
		// still bubbles its key presses here.
		if (
			!(event.target instanceof Element) ||
			!event.currentTarget.contains(event.target)
		) {
			return;
		}

		// A lightbox host keeps a preview open after its list unmounts, and a
		// click on a detached button opens nothing.
		if (!trigger.isConnected) return;

		// The arrow keys scroll a wide code block or table that holds the focus.
		for (
			let element: Element | null = event.target;
			element && event.currentTarget.contains(element);
			element = element.parentElement
		) {
			if (scrollsHorizontally(element)) return;
		}

		const group = trigger.closest("[data-attachment-group]");
		if (!group) return;
		const buttons = Array.from(
			group.querySelectorAll<HTMLButtonElement>(
				"button[data-attachment-preview]:enabled",
			),
		);
		const index = buttons.indexOf(trigger);
		if (index < 0 || buttons.length < 2) return;

		const step = event.key === "ArrowLeft" ? -1 : 1;
		event.preventDefault();
		event.stopPropagation();
		// Without a flush, React would update a dialog of the same type in
		// place and the next file would open at this one's scroll position.
		flushSync(onClose);
		buttons[(index + step + buttons.length) % buttons.length].click();
	},
});
