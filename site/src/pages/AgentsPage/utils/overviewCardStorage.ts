import {
	type ChatOverviewSection,
	ChatOverviewSections,
} from "#/api/typesGenerated";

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

const isChatOverviewSection = (value: unknown): value is ChatOverviewSection =>
	ChatOverviewSections.some((section) => section === value);

export const collapsedOverviewSectionsStorageKeyPrefix =
	"agents.overview-card-collapsed-sections.";

/**
 * The sections the user collapsed in one chat. Sections start expanded, so an
 * absent or unreadable entry means none is collapsed.
 */
export function getPersistedCollapsedOverviewSections(
	chatID: string,
): ChatOverviewSection[] {
	const value = localStorage.getItem(
		`${collapsedOverviewSectionsStorageKeyPrefix}${chatID}`,
	);
	if (!value) {
		return [];
	}

	try {
		const parsed: unknown = JSON.parse(value);
		return Array.isArray(parsed) ? parsed.filter(isChatOverviewSection) : [];
	} catch {
		return [];
	}
}

/** Keeps no entry for a chat whose sections are all expanded. */
export function savePersistedCollapsedOverviewSections(
	chatID: string,
	sections: readonly ChatOverviewSection[],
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
