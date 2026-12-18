import type { UseQueryOptions } from "react-query";
import type { FilterCategory, FilterOption } from "./types";

/**
 * Delay after the last keystroke before typed text is sent to each category's
 * `getOptions`. `couldBeFilterSearch` decides whether the text then reaches
 * `onChange`.
 */
export const SEARCH_DEBOUNCE_MS = 300;

const filterComboboxOptionsKey = (categoryKey: string, query: string) =>
	["filterCombobox", "options", categoryKey, query] as const;

type OptionsSource = Pick<
	FilterCategory,
	"optionsKey" | "getOptions" | "pinnedOptions"
>;

const matchingPinnedOptions = (
	pinnedOptions: readonly FilterOption[],
	query: string,
): FilterOption[] => {
	const normalized = query.trim().toLowerCase();
	if (normalized.length === 0) {
		return [...pinnedOptions];
	}
	return pinnedOptions.filter((option) =>
		[option.label, option.appliedLabel, option.value].some((text) =>
			text?.toLowerCase().includes(normalized),
		),
	);
};

/**
 * react-query options for one category's options at `query`, pinned options
 * first. The category is optional so an active-category key that no longer
 * resolves to a category degrades to an empty result instead of throwing.
 */
export const filterComboboxOptions = (
	category: OptionsSource | undefined,
	query: string,
	enabled: boolean,
) => {
	return {
		queryKey: filterComboboxOptionsKey(category?.optionsKey ?? "", query),
		queryFn: async (): Promise<readonly FilterOption[]> => {
			if (!category) {
				return [];
			}
			const pinned = matchingPinnedOptions(category.pinnedOptions ?? [], query);
			const loaded = await category.getOptions(query);
			return pinned.length === 0 ? loaded : [...pinned, ...loaded];
		},
		enabled,
	} satisfies UseQueryOptions<readonly FilterOption[]>;
};
