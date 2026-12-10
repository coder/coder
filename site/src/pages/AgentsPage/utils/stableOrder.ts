/**
 * Orders `items` like `frozenItems`, keeping the rows of `frozenItems` that
 * are still in `items` where they were. A row that is new to the list goes
 * after every kept row that precedes it in `items`, or first if none does,
 * so no kept row changes its order relative to another. A new row is held
 * back until the order unfreezes, unless `showsWhileFrozen` accepts it or it
 * shows after every row of its own section, so a page loaded while frozen
 * still appears. A row that would start a section shows only when no listed
 * section comes after it. `keep` builds each kept row from its frozen copy
 * and its current value, and `sectionIndexOf` gives the position of the
 * section a row is listed under, as the sections show in display order.
 */
export const reconcileStableOrder = <T>(
	frozenItems: readonly T[],
	items: readonly T[],
	getId: (item: T) => string,
	keep: (frozenItem: T, item: T) => T,
	showsWhileFrozen: (item: T) => boolean,
	sectionIndexOf: (item: T) => number,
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
			// A kept row that moved up in `items` must not pull later new rows
			// above the kept rows they follow.
			insertAt = Math.max(
				insertAt,
				result.findIndex((kept) => getId(kept) === id) + 1,
			);
			continue;
		}
		const section = sectionIndexOf(item);
		const isInSection = (row: T) => sectionIndexOf(row) === section;
		const endsListedSection =
			result.some(isInSection) && !result.slice(insertAt).some(isInSection);
		const startsLastSection = result.every(
			(row) => sectionIndexOf(row) < section,
		);
		if (!endsListedSection && !startsLastSection && !showsWhileFrozen(item)) {
			continue;
		}
		result.splice(insertAt, 0, item);
		resultIds.add(id);
		insertAt++;
	}
	return result;
};
