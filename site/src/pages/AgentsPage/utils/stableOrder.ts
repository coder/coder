/**
 * Orders `items` like `frozenItems`, keeping the rows of `frozenItems` that
 * are still in `items` where they were. A row that is new to the list goes
 * after every kept row that precedes it in `items`, or first if none does,
 * so no kept row changes its order relative to another. A new row is held
 * back until the order unfreezes, unless `showsWhileFrozen` accepts it, it
 * lands after every row, or it lands after every row of a section that
 * already lists rows, so a page loaded while frozen still appears. `keep`
 * builds each kept row from its frozen copy and its current value.
 */
export const reconcileStableOrder = <T>(
	frozenItems: readonly T[],
	items: readonly T[],
	getId: (item: T) => string,
	keep: (frozenItem: T, item: T) => T,
	showsWhileFrozen: (item: T) => boolean,
	sectionOf: (item: T) => string,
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
		const section = sectionOf(item);
		const isInSection = (row: T) => sectionOf(row) === section;
		const endsListedSection =
			result.slice(0, insertAt).some(isInSection) &&
			!result.slice(insertAt).some(isInSection);
		if (
			insertAt < result.length &&
			!endsListedSection &&
			!showsWhileFrozen(item)
		) {
			continue;
		}
		result.splice(insertAt, 0, item);
		resultIds.add(id);
		insertAt++;
	}
	return result;
};
