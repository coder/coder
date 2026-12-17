import { returnFocusTo } from "./useDialogFocusReturn";

/** Reuse the visible preview buttons so navigation follows list order,
 * filtering, expiry and each attachment's existing loading behavior. */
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
			event.shiftKey ||
			!(event.target instanceof Node) ||
			!event.currentTarget.contains(event.target)
		) {
			return;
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
		onClose();
		buttons[(index + step + buttons.length) % buttons.length].click();
	},
});
