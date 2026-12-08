import type { ChatOverviewSection } from "#/api/typesGenerated";

/** The order until the user's saved order loads. */
export const defaultOverviewSectionOrder: readonly ChatOverviewSection[] = [
	"repositories",
	"pull_requests",
	"subagents",
	"attachments",
];

/**
 * Moves one of the shown sections to another place among the shown ones. A
 * section the card does not show keeps its place in the order, so it returns
 * where the user left it.
 */
export const moveOverviewSection = (
	order: readonly ChatOverviewSection[],
	shown: readonly ChatOverviewSection[],
	from: number,
	to: number,
): ChatOverviewSection[] => {
	const moved = shown.toSpliced(from, 1).toSpliced(to, 0, shown[from]);
	let next = 0;
	return order.map((section) =>
		shown.includes(section) ? moved[next++] : section,
	);
};
