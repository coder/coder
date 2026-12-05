import { useState } from "react";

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
	 * Restarts the frozen order from the current items when it changes, as
	 * after the user picks new filters while the list is frozen.
	 */
	readonly resetKey?: string;
};

const keepCurrent = <T>(_frozenItem: T, item: T): T => item;

/**
 * Orders `items` like `frozenItems`, keeping the rows of `frozenItems` that
 * are still in `items` where they were. A row that is new to the list goes
 * after the nearest row that precedes it in `items`, or first if none does,
 * so no kept row changes its order relative to another.
 */
const reconcileStableOrder = <T>(
	frozenItems: readonly T[],
	items: readonly T[],
	getId: (item: T) => string,
	keep: (frozenItem: T, item: T) => T,
): T[] => {
	const itemById = new Map(items.map((item) => [getId(item), item]));
	const result: T[] = [];
	const resultIds = new Set<string>();
	for (const frozenItem of frozenItems) {
		const id = getId(frozenItem);
		const item = itemById.get(id);
		if (item !== undefined && !resultIds.has(id)) {
			result.push(keep(frozenItem, item));
			resultIds.add(id);
		}
	}
	if (resultIds.size === itemById.size) {
		return result;
	}
	let insertAt = 0;
	for (const item of items) {
		const id = getId(item);
		if (resultIds.has(id)) {
			insertAt = result.findIndex((kept) => getId(kept) === id) + 1;
			continue;
		}
		result.splice(insertAt, 0, item);
		resultIds.add(id);
		insertAt++;
	}
	return result;
};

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
 * and new rows are placed as {@link reconcileStableOrder} describes. Once
 * `frozen` turns false, the list takes the order of `items` again.
 */
export const useStableOrder = <T>(
	items: readonly T[],
	{ getId, frozen, keep = keepCurrent, resetKey }: UseStableOrderOptions<T>,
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
	const ordered = reconcileStableOrder(frozenOrder.items, items, getId, keep);
	// Remembering the new order keeps an added row where it first appeared.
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
