/**
 * Returns a ref callback that calls onFocusLost when React removes the node
 * while focus is inside it. React runs ref cleanups before it removes the
 * node, so focus has not fallen to the page body yet. A re-render runs the
 * cleanup too, but leaves the node connected.
 */
export const onRemovalWhileFocused =
	(onFocusLost: () => void) => (node: HTMLElement | null) => () => {
		if (!node?.contains(document.activeElement)) {
			return;
		}
		queueMicrotask(() => {
			if (!node.isConnected && document.activeElement === document.body) {
				onFocusLost();
			}
		});
	};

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
