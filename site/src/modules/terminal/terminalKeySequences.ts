/**
 * The modifiers latched on the key bar. Each one applies to the next key,
 * from the bar or the phone keyboard, and then clears.
 */
export type TerminalModifiers = Readonly<{
	ctrl: boolean;
	alt: boolean;
	shift: boolean;
}>;

/** A modifier the key bar can latch. */
export type TerminalModifier = keyof TerminalModifiers;

/** The cleared latch: the initial state, restored after each key is sent. */
export const NO_MODIFIERS: TerminalModifiers = {
	ctrl: false,
	alt: false,
	shift: false,
};

type TerminalArrowKey = "ArrowUp" | "ArrowDown" | "ArrowRight" | "ArrowLeft";

/** A non-modifier key on the on-screen key bar. */
export type TerminalBarKey =
	| "Escape"
	| "Tab"
	| TerminalArrowKey
	| "|"
	| "~"
	| "/"
	| "-";

const ESC = "\x1b";

/**
 * Shift+Enter: an escaped carriage return, which applications typically take
 * as a literal newline.
 */
export const ESCAPED_CARRIAGE_RETURN = `${ESC}\r`;

const ARROW_FINAL_BYTES: Record<TerminalArrowKey, string> = {
	ArrowUp: "A",
	ArrowDown: "B",
	ArrowRight: "C",
	ArrowLeft: "D",
};

const isArrowKey = (key: TerminalBarKey): key is TerminalArrowKey => {
	return key in ARROW_FINAL_BYTES;
};

/** Reports whether any modifier is latched. */
export const hasModifiers = (modifiers: TerminalModifiers): boolean => {
	return modifiers.ctrl || modifiers.alt || modifiers.shift;
};

/**
 * Maps a character to the control character a terminal sends for Ctrl plus
 * that character, or returns it unchanged when Ctrl has no mapping for it.
 */
const toControlCharacter = (char: string): string => {
	if (char === "?") {
		return "\x7f";
	}
	if (char === " ") {
		return "\x00";
	}
	const code = char.charCodeAt(0);
	const upperCode = code >= 0x61 && code <= 0x7a ? code - 0x20 : code;
	// "@", "A" to "Z", "[", "\", "]", "^" and "_" map to 0x00 through 0x1f.
	if (upperCode >= 0x40 && upperCode <= 0x5f) {
		return String.fromCharCode(upperCode - 0x40);
	}
	return char;
};

/**
 * Applies latched modifiers to a single character of input: Ctrl maps it to a
 * control character, Alt prefixes ESC, and Shift only changes Enter, which
 * becomes an escaped carriage return.
 */
export const applyModifiersToCharacter = (
	char: string,
	modifiers: TerminalModifiers,
): string => {
	if (modifiers.shift && char === "\r") {
		return ESCAPED_CARRIAGE_RETURN;
	}
	const base = modifiers.ctrl ? toControlCharacter(char) : char;
	return modifiers.alt ? `${ESC}${base}` : base;
};

/**
 * Returns the bytes for a key bar key. Arrows follow the xterm conventions:
 * SS3 in application cursor mode, CSI otherwise, and CSI with a modifier
 * parameter whenever a modifier is latched.
 */
export const encodeBarKey = (
	key: TerminalBarKey,
	modifiers: TerminalModifiers,
	applicationCursorKeys: boolean,
): string => {
	if (isArrowKey(key)) {
		const finalByte = ARROW_FINAL_BYTES[key];
		if (hasModifiers(modifiers)) {
			const parameter =
				1 +
				(modifiers.shift ? 1 : 0) +
				(modifiers.alt ? 2 : 0) +
				(modifiers.ctrl ? 4 : 0);
			return `${ESC}[1;${parameter}${finalByte}`;
		}
		return `${ESC}${applicationCursorKeys ? "O" : "["}${finalByte}`;
	}

	const altPrefix = modifiers.alt ? ESC : "";
	if (key === "Escape") {
		return `${altPrefix}${ESC}`;
	}
	if (key === "Tab") {
		const tab = modifiers.shift ? `${ESC}[Z` : "\t";
		return `${altPrefix}${tab}`;
	}
	return applyModifiersToCharacter(key, modifiers);
};
