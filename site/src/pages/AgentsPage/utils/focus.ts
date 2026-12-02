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
 * Focuses the first of the elements that the browser renders, since a
 * control that CSS hides on a small screen cannot take focus. Returns whether
 * one took it.
 */
export const focusFirstVisible = (
	elements: readonly (HTMLElement | null)[],
): boolean => {
	const target = elements.find(
		(element) => element?.isConnected && (element.checkVisibility?.() ?? true),
	);
	target?.focus();
	return target !== undefined;
};
