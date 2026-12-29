/** The overview card's sections, in their default order. */
export const overviewSectionIds = [
	"automations",
	"repositories",
	"pull_requests",
	"subagents",
	"attachments",
] as const;

/** Names one section, in storage as well as in the card. */
export type OverviewSectionId = (typeof overviewSectionIds)[number];

/** What the card calls each section. */
export const overviewSectionNames: Record<OverviewSectionId, string> = {
	automations: "Automations",
	repositories: "Repositories",
	pull_requests: "Branches",
	subagents: "Subagents",
	attachments: "Attachments",
};

/**
 * Every section, in the stored order. The stored list comes from the user's
 * preferences, so it can hold IDs this version does not know and lack ones it
 * does: unknown IDs are dropped, and missing ones follow in default order.
 */
export const resolveOverviewSectionOrder = (
	stored: readonly string[],
): OverviewSectionId[] => {
	const rank = (section: OverviewSectionId) => {
		const index = stored.indexOf(section);
		return index === -1
			? stored.length + overviewSectionIds.indexOf(section)
			: index;
	};
	return overviewSectionIds.toSorted((a, b) => rank(a) - rank(b));
};

/**
 * Moves one of the shown sections to another shown position. Hidden sections
 * keep their slots in the order. Returns nothing when the order stays the
 * same.
 */
export const moveOverviewSection = (
	order: readonly OverviewSectionId[],
	shown: readonly OverviewSectionId[],
	from: number,
	to: number,
): OverviewSectionId[] | undefined => {
	if (from === to) {
		return undefined;
	}
	const moved = shown.toSpliced(from, 1).toSpliced(to, 0, shown[from]);
	let next = 0;
	return order.map((section) =>
		shown.includes(section) ? moved[next++] : section,
	);
};
