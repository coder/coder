import { useState } from "react";
import { reconcileStableOrder } from "../utils/stableOrder";

type UseStableOrderOptions<T> = {
	readonly getId: (item: T) => string;
	/** While true, items that stay in the list keep their positions. */
	readonly frozen: boolean;
	/**
	 * Builds a kept row from its frozen copy and its current value. Defaults to
	 * the current value; pass it to freeze more, such as a row's section.
	 */
	readonly keep?: (frozenItem: T, item: T) => T;
	/**
	 * Shows a row that is new to the list even while frozen, as for the chat
	 * the user just opened or created, at the cost of moving the rows below.
	 */
	readonly showsWhileFrozen: (item: T) => boolean;
	/**
	 * Gives the position of the section a row is listed under, for a list
	 * shown in sections, so a new row can show at the end of its section.
	 */
	readonly sectionIndexOf?: (item: T) => number;
	/**
	 * Restarts the frozen order from the current items when it changes, as
	 * after the user picks new filters while the list is frozen.
	 */
	readonly resetKey: string;
};

// React Compiler cannot compile an arrow function written as a parameter
// default, so the defaults live here.
const keepCurrent = <T>(_frozenItem: T, item: T): T => item;
const singleSection = () => 0;

const haveSameIds = <T>(
	a: readonly T[],
	b: readonly T[],
	getId: (item: T) => string,
) => a.length === b.length && a.every((item, i) => getId(item) === getId(b[i]));

type FrozenOrder<T> = {
	readonly items: readonly T[];
	readonly resetKey: string;
};

/**
 * Holds a list's row order while `frozen` is true, so a row does not slide
 * away from the pointer. {@link reconcileStableOrder} places new rows.
 */
export const useStableOrder = <T>(
	items: readonly T[],
	{
		getId,
		frozen,
		keep = keepCurrent,
		showsWhileFrozen,
		sectionIndexOf = singleSection,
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
		sectionIndexOf,
	);
	// Remembering the new order keeps a shown row where it first appeared.
	if (!haveSameIds(ordered, frozenOrder.items, getId)) {
		setFrozenOrder({ items: ordered, resetKey });
	}
	return ordered;
};
