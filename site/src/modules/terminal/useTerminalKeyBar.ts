import type { Terminal } from "@xterm/xterm";
import { useRef, useState } from "react";
import {
	applyModifiersToCharacter,
	encodeBarKey,
	hasModifiers,
	NO_MODIFIERS,
	type TerminalBarKey,
	type TerminalModifier,
	type TerminalModifiers,
} from "./terminalKeySequences";

type UseTerminalKeyBarResult = Readonly<{
	modifiers: TerminalModifiers;
	toggleModifier: (modifier: TerminalModifier) => void;
	sendKey: (key: TerminalBarKey) => void;
	/**
	 * Applies latched modifiers to data from the terminal's `onData` event and
	 * clears them. Multi-character data, such as a paste or a terminal report,
	 * passes through and leaves the latch in place.
	 */
	applyModifiers: (data: string) => string;
}>;

/**
 * Holds the on-screen key bar's latched modifiers and sends bar keys to the
 * terminal.
 */
export const useTerminalKeyBar = (
	terminal: Terminal | undefined,
): UseTerminalKeyBarResult => {
	const [modifiers, setModifiers] = useState(NO_MODIFIERS);
	// onData can fire several times before React re-renders, so the latch is
	// read from a ref to apply it exactly once.
	const modifiersRef = useRef(NO_MODIFIERS);
	const updateModifiers = (next: TerminalModifiers) => {
		modifiersRef.current = next;
		setModifiers(next);
	};

	const toggleModifier = (modifier: TerminalModifier) => {
		const current = modifiersRef.current;
		updateModifiers({ ...current, [modifier]: !current[modifier] });
	};

	const sendKey = (key: TerminalBarKey) => {
		if (!terminal) {
			return;
		}
		const data = encodeBarKey(
			key,
			modifiersRef.current,
			terminal.modes.applicationCursorKeysMode,
		);
		// Clear the latch first: input() fires onData synchronously, and the
		// data already carries the modifiers.
		updateModifiers(NO_MODIFIERS);
		terminal.input(data, true);
	};

	const applyModifiers = (data: string) => {
		const latched = modifiersRef.current;
		if (!hasModifiers(latched) || [...data].length !== 1) {
			return data;
		}
		updateModifiers(NO_MODIFIERS);
		return applyModifiersToCharacter(data, latched);
	};

	return { modifiers, toggleModifier, sendKey, applyModifiers };
};
