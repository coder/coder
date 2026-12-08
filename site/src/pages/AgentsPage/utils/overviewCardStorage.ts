/** Holds "false" after the user hides the overview card. */
export const overviewCardOpenStorageKey = "agents.overview-card-open";

/**
 * Returns true when nothing is saved, so the card shows until the user first
 * hides it.
 */
export function getPersistedOverviewCardOpen(): boolean {
	return localStorage.getItem(overviewCardOpenStorageKey) !== "false";
}

/** Stores the open state for every chat. */
export function savePersistedOverviewCardOpen(open: boolean): void {
	localStorage.setItem(overviewCardOpenStorageKey, String(open));
}

const overviewSectionIds = [
	"repositories",
	"pull_requests",
	"subagents",
	"attachments",
] as const;

/** A section of the overview card that the user can collapse. */
export type OverviewSectionId = (typeof overviewSectionIds)[number];

const isOverviewSectionId = (value: unknown): value is OverviewSectionId =>
	overviewSectionIds.some((id) => id === value);

export const collapsedOverviewSectionsStorageKeyPrefix =
	"agents.overview-card-collapsed-sections.";

/**
 * The sections the user collapsed in one chat. Sections start expanded, so an
 * absent or unreadable entry means none is collapsed.
 */
export function getPersistedCollapsedOverviewSections(
	chatID: string,
): OverviewSectionId[] {
	const value = localStorage.getItem(
		`${collapsedOverviewSectionsStorageKeyPrefix}${chatID}`,
	);
	if (!value) {
		return [];
	}

	try {
		const parsed: unknown = JSON.parse(value);
		return Array.isArray(parsed) ? parsed.filter(isOverviewSectionId) : [];
	} catch {
		return [];
	}
}

/** Keeps no entry for a chat whose sections are all expanded. */
export function savePersistedCollapsedOverviewSections(
	chatID: string,
	sections: readonly OverviewSectionId[],
): void {
	if (sections.length === 0) {
		clearPersistedCollapsedOverviewSections(chatID);
		return;
	}
	localStorage.setItem(
		`${collapsedOverviewSectionsStorageKeyPrefix}${chatID}`,
		JSON.stringify(sections),
	);
}

export function clearPersistedCollapsedOverviewSections(chatID: string): void {
	localStorage.removeItem(
		`${collapsedOverviewSectionsStorageKeyPrefix}${chatID}`,
	);
}
