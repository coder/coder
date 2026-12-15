import { isMac } from "#/utils/platform";
import type { ChipDescription } from "./filterQuery";
import { FilterComboboxStatus } from "./primitives";
import type { useFilterChips } from "./useFilterChips";

type ChipSelection = Pick<
	ReturnType<typeof useFilterChips>,
	"chipValues" | "inCategory" | "currentHighlight" | "removal"
>;

// A removed pill's chip no longer widens, so its label comes from the
// category rather than `pillToggle`.
const chipPartText = (chip: ChipDescription, pill: boolean) => {
	const pillLabel = chip.category?.scopeToggle?.pillLabel;
	return pill && pillLabel
		? `${pillLabel} on ${chip.displayText}`
		: chip.displayText;
};

const highlightAnnouncement = (
	selection: ChipSelection,
	partText: (token: string, pill: boolean) => string,
) => {
	const highlight = selection.currentHighlight();
	const count = selection.chipValues.length;
	if (highlight?.kind === "part") {
		// sentence-case-expect: Backspace is a key name.
		return `${partText(highlight.token, highlight.pill)} selected. Press Backspace to remove it.`;
	}
	if (highlight?.kind !== "all") {
		return "";
	}
	return count === 1
		? // sentence-case-expect: Backspace is a key name.
			"1 filter selected. Press Backspace to remove it."
		: // sentence-case-expect: Backspace is a key name.
			`All ${count} filters selected. Press Backspace to clear them.`;
};

const removalAnnouncement = (
	{ removal }: ChipSelection,
	partText: (token: string, pill: boolean) => string,
) => {
	if (removal?.kind === "cleared") {
		return "All filters cleared.";
	}
	return removal ? `Removed ${partText(removal.token, removal.pill)}.` : "";
};

const inputDescription = (
	selection: ChipSelection,
	describeChip: (token: string) => ChipDescription,
) => {
	// Chips and their scope pills, as the arrow keys step through them.
	const appliedFilters = selection.chipValues.flatMap((token) => {
		const chip = describeChip(token);
		return chip.pillToggle
			? [chipPartText(chip, false), chipPartText(chip, true)]
			: [chipPartText(chip, false)];
	});
	if (appliedFilters.length === 0) {
		return "";
	}
	const selectAllKey = isMac() ? "Command" : "Control";
	// Inside a category Backspace leaves it, so the keys are not described.
	const keyHint = selection.inCategory
		? ""
		: ` With the search empty, press Backspace to select the last filter, then Backspace again to remove it. Press ${selectAllKey} A, then Backspace, to clear all filters.`;
	return `Filters applied: ${appliedFilters.join(", ")}.${keyHint}`;
};

type FilterComboboxChipStatusProps = {
	/** Id the input's `aria-describedby` references. */
	descriptionId: string;
	selection: ChipSelection;
	describeChip: (token: string) => ChipDescription;
	/** Menu states are announced only while it is open. */
	menuOpen: boolean;
	menuMessages: readonly (string | undefined)[];
};

/**
 * Announces chip selection and removal with the menu's states, and describes
 * the applied filters, since chips are out of the Tab order (#29962).
 */
export function FilterComboboxChipStatus({
	descriptionId,
	selection,
	describeChip,
	menuOpen,
	menuMessages,
}: FilterComboboxChipStatusProps) {
	const partText = (token: string, pill: boolean) =>
		chipPartText(describeChip(token), pill);
	const message = [
		highlightAnnouncement(selection, partText),
		removalAnnouncement(selection, partText),
		...(menuOpen ? menuMessages : []),
	]
		.filter(Boolean)
		.join(" ");
	return (
		<>
			{/* Outside the popup, so chip changes after Escape are announced. */}
			<FilterComboboxStatus>{message}</FilterComboboxStatus>
			<span id={descriptionId} hidden>
				{inputDescription(selection, describeChip)}
			</span>
		</>
	);
}
