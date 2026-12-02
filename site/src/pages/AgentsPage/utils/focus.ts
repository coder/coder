/**
 * Focuses the first of the elements that takes focus, since a control that
 * CSS hides on a small screen cannot. Safari before 17.4 lacks
 * `checkVisibility()`, so a candidate counts only once it is the active
 * element. Returns whether one took focus.
 */
export const focusFirstVisible = (
	elements: readonly (HTMLElement | null)[],
): boolean =>
	elements.some((element) => {
		if (!element?.isConnected || element.checkVisibility?.() === false) {
			return false;
		}
		element.focus();
		return element.ownerDocument.activeElement === element;
	});
