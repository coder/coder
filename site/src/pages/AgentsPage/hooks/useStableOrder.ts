import { useState } from "react";
import { reconcileStableOrder } from "../utils/stableOrder";

type UseStableOrderOptions<T> = {
	readonly getId: (item: T) => string;
	/** While true, items that stay in the list keep their positions. */
	readonly frozen: boolean;
	/**
	 * Builds a kept row from its frozen copy and its current value. Defaults
	 * to the current value, so only the position is frozen. Pass this to
	 * freeze more, such as the section a row is listed under.
	 */
	readonly keep?: (frozenItem: T, item: T) => T;
	/**
	 * Shows a row that is new to the list even while frozen, as for the chat
	 * the user just opened or created, at the cost of moving the rows below.
	 */
	readonly showsWhileFrozen: (item: T) => boolean;
	/**
	 * Names the section a row is listed under, for a list shown in
	 * sections. A new row then shows once no kept row of its own section
	 * comes after it, so a page loaded while frozen fills in each section.
	 */
	readonly sectionOf?: (item: T) => string;
	/**
	 * Restarts the frozen order from the current items when it changes, as
	 * after the user picks new filters while the list is frozen.
	 */
	readonly resetKey?: string;
};

const keepCurrent = <T>(_frozenItem: T, item: T): T => item;

const haveSameIds = <T>(
	a: readonly T[],
	b: readonly T[],
	getId: (item: T) => string,
) => a.length === b.length && a.every((item, i) => getId(item) === getId(b[i]));

type FrozenOrder<T> = {
	readonly items: readonly T[];
	readonly resetKey: string | undefined;
};

/**
 * Keeps a list's rows from moving while `frozen` is true, as while the
 * pointer is over the list, so a row does not slide away from the cursor.
 * Rows still update their contents, rows that leave the list disappear,
 * and new rows are held back or placed as {@link reconcileStableOrder}
 * describes. Once `frozen` turns false, the list takes the order of `items`
 * again.
 */
export const useStableOrder = <T>(
	items: readonly T[],
	{
		getId,
		frozen,
		keep = keepCurrent,
		showsWhileFrozen,
		sectionOf,
		resetKey,
	}: UseStableOrderOptions<T>,
): readonly T[] => {
	const [frozenOrder, setFrozenOrder] = useState<FrozenOrder<T> | null>(null);
	if (!frozen) {
		if (frozenOrder !== null) {
			setFrozenOrder(null);
		}
		return items;
	}
	if (frozenOrder === null || frozenOrder.resetKey !== resetKey) {
		setFrozenOrder({ items, resetKey });
		return items;
	}
	const ordered = reconcileStableOrder(
		frozenOrder.items,
		items,
		getId,
		keep,
		showsWhileFrozen,
		sectionOf,
	);
	// Remembering the new order keeps a shown row where it first appeared.
	if (!haveSameIds(ordered, frozenOrder.items, getId)) {
		setFrozenOrder({ items: ordered, resetKey });
	}
	return ordered;
};

/**
 * Reports whether the pointer is over a list or keyboard focus is in it, as
 * a reason to hold its order with {@link useStableOrder}. Spread `listProps`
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
