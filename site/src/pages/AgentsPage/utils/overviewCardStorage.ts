import { type OverviewSectionId, overviewSectionIds } from "./overviewSections";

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

/** Holds each chat's collapsed overview sections, as chat ID to section IDs. */
export const collapsedSectionsStorageKey =
	"agents.overview-card-collapsed-sections";

/** Chats whose collapsed sections stay stored; the oldest changes go first. */
const MAX_COLLAPSED_SECTIONS_CHATS = 100;

/** Reads chat ID to collapsed section IDs, oldest change first. */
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

/** A chat with nothing stored has every section expanded. */
export function getPersistedCollapsedSections(
	chatId: string,
): OverviewSectionId[] {
	const stored = readCollapsedSections().find(([id]) => id === chatId)?.[1];
	return overviewSectionIds.filter((section) => stored?.includes(section));
}

/**
 * Collapses or expands one section of one chat, and returns the chat's
 * collapsed sections.
 */
export function togglePersistedCollapsedSection(
	chatId: string,
	section: OverviewSectionId,
): OverviewSectionId[] {
	const collapsed = getPersistedCollapsedSections(chatId);
	const next = collapsed.includes(section)
		? collapsed.filter((id) => id !== section)
		: [...collapsed, section];
	const chats = readCollapsedSections().filter(([id]) => id !== chatId);
	if (next.length > 0) {
		chats.push([chatId, next]);
	}
	localStorage.setItem(
		collapsedSectionsStorageKey,
		JSON.stringify(
			Object.fromEntries(chats.slice(-MAX_COLLAPSED_SECTIONS_CHATS)),
		),
	);
	return next;
}
