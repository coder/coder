import { type OverviewSectionId, overviewSectionIds } from "./overviewSections";

/** Stores per-chat overview section visibility preferences. */
export const collapsedSectionsStorageKey =
	"agents.overview-card-collapsed-sections";

/** Chats whose collapsed sections stay stored; the oldest changes go first. */
const MAX_COLLAPSED_SECTIONS_CHATS = 100;

/** Reads collapsed section IDs and expansion markers, oldest chat change first. */
const readCollapsedSections = (): Array<[string, string[]]> => {
	try {
		const stored: unknown = JSON.parse(
			localStorage.getItem(collapsedSectionsStorageKey) ?? "{}",
		);
		if (typeof stored !== "object" || stored === null) {
			return [];
		}
		return Object.entries(stored).filter(
			(entry): entry is [string, string[]] =>
				Array.isArray(entry[1]) &&
				entry[1].every((section) => typeof section === "string"),
		);
	} catch {
		return [];
	}
};

// Older entries recorded only collapsed sections. An explicit expansion
// distinguishes opening Branches from changing another section's preference.
const branchesExpandedMarker = "expanded:pull_requests";

/** Returns the chat's collapsed sections, with Branches collapsed by default. */
export function getPersistedCollapsedSections(
	chatId: string,
): OverviewSectionId[] {
	const stored = readCollapsedSections().find(([id]) => id === chatId)?.[1];
	return overviewSectionIds.filter((section) =>
		section === "pull_requests"
			? !stored?.includes(branchesExpandedMarker)
			: stored?.includes(section),
	);
}

/** Updates one section without replacing preferences saved by another tab. */
export function setPersistedSectionCollapsed(
	chatId: string,
	section: OverviewSectionId,
	collapsed: boolean,
): void {
	const stored = readCollapsedSections();
	const sections = new Set(stored.find(([id]) => id === chatId)?.[1]);
	if (section === "pull_requests") {
		sections.delete(section);
		if (collapsed) sections.delete(branchesExpandedMarker);
		else sections.add(branchesExpandedMarker);
	} else if (collapsed) {
		sections.add(section);
	} else {
		sections.delete(section);
	}
	const chats = stored.filter(([id]) => id !== chatId);
	if (sections.size > 0) {
		chats.push([chatId, [...sections]]);
	}
	try {
		localStorage.setItem(
			collapsedSectionsStorageKey,
			JSON.stringify(
				Object.fromEntries(chats.slice(-MAX_COLLAPSED_SECTIONS_CHATS)),
			),
		);
	} catch {
		// The card still works in memory when browser storage is unavailable.
	}
}
