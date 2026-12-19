/**
 * Orders `items` like `frozenItems`, dropping rows that left. A new row is
 * held back unless it ends its section, starts a section after every listed
 * one, or `showsWhileFrozen` accepts it, so a page loaded while frozen shows.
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
