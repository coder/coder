import { useMemo, useState } from "react";
import { isMac, MODIFIER_KEYS } from "#/utils/platform";
import { queryToChips } from "./filterQuery";

/**
 * Chips selected from the input for removal: every chip after Cmd+A (Ctrl+A
 * off macOS) once the input's text, if any, is all selected, or one chip or
 * scope pill after Backspace in the empty input.
 */
type ChipHighlight =
	| { kind: "all" }
	| { kind: "part"; token: string; pill: boolean };

/**
 * The last chip removal, kept for the live region until the next key, focus,
 * or menu toggle, so it is not read again when a menu status joins it.
 */
type ChipRemoval =
	| { kind: "removed"; token: string; pill: boolean }
	| { kind: "cleared" };

/** One chip, or the scope pill on it when `pill` is set. */
type ChipPart = Extract<ChipHighlight, { kind: "part" }>;

const isSameChipPart = (
	part: Pick<ChipPart, "token" | "pill">,
	other: Pick<ChipPart, "token" | "pill">,
) => part.token === other.token && part.pill === other.pill;

const isRemovalKey = (key: string) => key === "Backspace" || key === "Delete";

const isSelectAllKey = (event: React.KeyboardEvent<HTMLInputElement>) =>
	event.key.toLowerCase() === "a" &&
	(isMac() ? event.metaKey : event.ctrlKey) &&
	!event.altKey &&
	!event.shiftKey;

const selectsWholeText = (input: HTMLInputElement) =>
	input.selectionStart === 0 && input.selectionEnd === input.value.length;

type ChipActions = {
	clearAll: () => void;
	removeChip: (token: string) => void;
	removeScopePill: (categoryKey: string) => void;
	toggleMenu: () => void;
};

/**
 * The chips `value` applies, and their keyboard selection from the search
 * input. The first Backspace in the empty input highlights the last chip or
 * scope pill, the next removes it, and Left and Right move the highlight
 * between them.
 */
export const useFilterChips = ({
	value,
	chipKeys,
	inCategory,
	scopePillCategoryKey,
	actions,
}: {
	value: string;
	chipKeys: string[];
	/** A category is open, where Backspace in the empty input leaves it. */
	inCategory: boolean;
	/** Called only from handlers and after the hook returns, never during it. */
	scopePillCategoryKey: (token: string, chips: string[]) => string | undefined;
	/** Called only from handlers, like `scopePillCategoryKey`. */
	actions: () => ChipActions;
}) => {
	const chipValues = useMemo(
		() => queryToChips(value, chipKeys),
		[chipKeys, value],
	);
	const [highlightState, setHighlight] = useState<ChipHighlight | null>(null);
	const [removal, setRemoval] = useState<ChipRemoval | null>(null);

	// Chips and scope pills in the order they render, which Backspace and the
	// arrow keys step through.
	const chipParts = (chips: string[]): ChipPart[] =>
		chips.flatMap((token) => {
			const chip: ChipPart = { kind: "part", token, pill: false };
			return scopePillCategoryKey(token, chips)
				? [chip, { ...chip, pill: true }]
				: [chip];
		});
	// A highlight whose chip is gone, such as after a click removes it, lapses,
	// as does a single chip's once a category opens.
	const currentHighlight = () => {
		const live =
			highlightState?.kind === "part"
				? !inCategory &&
					chipParts(chipValues).some((part) =>
						isSameChipPart(part, highlightState),
					)
				: chipValues.length > 0;
		return live ? highlightState : null;
	};

	// Records each removal for the live region, from clicks and keys alike.
	const trackedActions: ChipActions = {
		clearAll: () => {
			setRemoval({ kind: "cleared" });
			actions().clearAll();
		},
		removeChip: (token) => {
			setRemoval({ kind: "removed", token, pill: false });
			actions().removeChip(token);
		},
		removeScopePill: (categoryKey) => {
			const token = chipValues.find(
				(chip) => scopePillCategoryKey(chip, chipValues) === categoryKey,
			);
			setRemoval(token ? { kind: "removed", token, pill: true } : null);
			actions().removeScopePill(categoryKey);
		},
		toggleMenu: () => {
			setRemoval(null);
			actions().toggleMenu();
		},
	};

	const removeHighlighted = (current: ChipHighlight, chips: string[]) => {
		const { clearAll, removeChip, removeScopePill } = trackedActions;
		if (current.kind === "all") {
			clearAll();
			return;
		}
		const pillCategoryKey = current.pill
			? scopePillCategoryKey(current.token, chips)
			: undefined;
		if (pillCategoryKey) {
			removeScopePill(pillCategoryKey);
		} else {
			removeChip(current.token);
		}
	};

	// A key that starts a highlight: Cmd+A (Ctrl+A off macOS) over the whole
	// input text, or the first Backspace in the empty input.
	const startedHighlight = (
		event: React.KeyboardEvent<HTMLInputElement>,
		chips: string[],
		highlight: ChipHighlight | null,
	): ChipHighlight | null => {
		const input = event.currentTarget;
		if (chips.length === 0 || highlight?.kind === "all") {
			return null;
		}
		if (isSelectAllKey(event) && selectsWholeText(input)) {
			return { kind: "all" };
		}
		return highlight === null && startsBackspaceHighlight(event)
			? (chipParts(chips).at(-1) ?? null)
			: null;
	};
	const startsBackspaceHighlight = (
		event: React.KeyboardEvent<HTMLInputElement>,
	) =>
		isRemovalKey(event.key) && event.currentTarget.value === "" && !inCategory;

	// Left stops at the first chip; Right past the last returns to the input.
	const steppedHighlight = (
		key: string,
		chips: string[],
		highlight: ChipPart,
	): ChipPart | null => {
		const parts = chipParts(chips);
		const index = parts.findIndex((part) => isSameChipPart(part, highlight));
		return key === "ArrowLeft"
			? (parts[Math.max(0, index - 1)] ?? null)
			: (parts[index + 1] ?? null);
	};

	// A key while a highlight is shown: Backspace removes it, Left and Right
	// move a single chip's, and any other key drops it unhandled.
	const wasHighlightKeyHandled = (
		event: React.KeyboardEvent<HTMLInputElement>,
		highlight: ChipHighlight,
		/** Chips as last emitted, which a pending typed-text lookup may lead. */
		chips: string[],
	) => {
		if (isRemovalKey(event.key)) {
			event.preventDefault();
			setHighlight(null);
			removeHighlighted(highlight, chips);
			return true;
		}
		const isArrow = event.key === "ArrowLeft" || event.key === "ArrowRight";
		if (highlight.kind === "part" && isArrow) {
			event.preventDefault();
			setHighlight(steppedHighlight(event.key, chips, highlight));
			return true;
		}
		setHighlight(null);
		return false;
	};

	// Handles a key that selects, moves between, or removes highlighted chips,
	// and returns whether it did. Modifier keys keep the highlight.
	const wasKeyHandled = (
		event: React.KeyboardEvent<HTMLInputElement>,
		/** Chips as last emitted, which a pending typed-text lookup may lead. */
		chips: string[],
	) => {
		setRemoval(null);
		const highlight = currentHighlight();
		const started = startedHighlight(event, chips, highlight);
		if (started) {
			event.preventDefault();
			setHighlight(started);
			return true;
		}
		if (highlight === null || MODIFIER_KEYS.has(event.key)) {
			return false;
		}
		return wasHighlightKeyHandled(event, highlight, chips);
	};

	const isHighlighted = (token: string, pill: boolean) => {
		const highlight = currentHighlight();
		return (
			highlight?.kind === "all" ||
			(highlight?.kind === "part" && isSameChipPart(highlight, { token, pill }))
		);
	};

	return {
		chipValues,
		inCategory,
		highlight: currentHighlight,
		removal,
		/** Focus returns from elsewhere, or a click moves the caret. */
		reset: () => {
			setHighlight(null);
			setRemoval(null);
		},
		actions: trackedActions,
		wasKeyHandled,
		isHighlighted,
	};
};
