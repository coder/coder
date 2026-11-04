import { useRef } from "react";

/**
 * Returns the element focus should return to. A menu item unmounts when its
 * menu closes, so focus returns to the button that opened the menu, which
 * Radix names as the menu's label.
 */
const getOpener = (focused: Element | null): HTMLElement | null => {
	const menuTriggerId = focused
		?.closest("[role='menu']")
		?.getAttribute("aria-labelledby");
	const opener = menuTriggerId
		? document.getElementById(menuTriggerId)
		: focused;
	return opener instanceof HTMLElement ? opener : null;
};

/**
 * Returns focus to the element that had it when a dialog opened. Dialogs
 * without a Radix DialogTrigger otherwise move focus to the document body when
 * they close. Spread the result onto the dialog's content.
 */
export const useOpenerFocusReturn = () => {
	const openerRef = useRef<HTMLElement | null>(null);

	return {
		onOpenAutoFocus: () => {
			// Radix calls this before it moves focus into the dialog.
			openerRef.current = getOpener(document.activeElement);
		},
		onCloseAutoFocus: (event: Event) => {
			const opener = openerRef.current;
			if (opener?.isConnected) {
				event.preventDefault();
				opener.focus();
			}
		},
	};
};
