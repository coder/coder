import { useState } from "react";
import { useDebouncedFunction } from "#/hooks/debounce";

// A pointer that has rested this long is not about to click, so the list
// stops holding its order for it.
const POINTER_REST_MS = 5000;

/**
 * Reports whether the pointer is moving over a list or keyboard focus is in
 * it, as a reason to hold its order with `useStableOrder`. Spread
 * `listProps` onto the list's container.
 */
export const useListInteraction = () => {
	const [isPointerActive, setIsPointerActive] = useState(false);
	const [isKeyboardFocusInList, setIsKeyboardFocusInList] = useState(false);
	const { debounced: releaseOnRest, cancelDebounce: cancelReleaseOnRest } =
		useDebouncedFunction(() => setIsPointerActive(false), POINTER_REST_MS);
	const markPointerActive = () => {
		setIsPointerActive(true);
		releaseOnRest();
	};
	return {
		isInteracting: isPointerActive || isKeyboardFocusInList,
		listProps: {
			onPointerEnter: markPointerActive,
			onPointerMove: markPointerActive,
			onPointerDown: markPointerActive,
			onWheel: markPointerActive,
			onPointerLeave: () => {
				cancelReleaseOnRest();
				setIsPointerActive(false);
			},
			// Focus from a click stays in the list after the pointer leaves, and
			// would keep the list frozen, so only keyboard focus counts.
			onFocus: (event: React.FocusEvent) =>
				setIsKeyboardFocusInList(event.target.matches(":focus-visible")),
			onBlur: (event: React.FocusEvent) => {
				if (!event.currentTarget.contains(event.relatedTarget)) {
					setIsKeyboardFocusInList(false);
				}
			},
		},
	};
};
