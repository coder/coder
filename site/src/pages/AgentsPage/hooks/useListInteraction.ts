import { useState } from "react";

/**
 * Reports whether the pointer is over a list or keyboard focus is in it, as
 * a reason to hold its order with `useStableOrder`. Spread `listProps`
 * onto the list's container.
 */
export const useListInteraction = () => {
	const [isPointerInList, setIsPointerInList] = useState(false);
	const [isKeyboardFocusInList, setIsKeyboardFocusInList] = useState(false);
	return {
		isInteracting: isPointerInList || isKeyboardFocusInList,
		listProps: {
			onPointerEnter: () => setIsPointerInList(true),
			onPointerLeave: () => setIsPointerInList(false),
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
