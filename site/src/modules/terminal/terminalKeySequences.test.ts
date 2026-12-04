import { describe, expect, it } from "vitest";
import {
	applyModifiersToCharacter,
	encodeBarKey,
	NO_MODIFIERS,
	type TerminalBarKey,
	type TerminalModifiers,
} from "./terminalKeySequences";

const CTRL: TerminalModifiers = { ...NO_MODIFIERS, ctrl: true };
const ALT: TerminalModifiers = { ...NO_MODIFIERS, alt: true };
const SHIFT: TerminalModifiers = { ...NO_MODIFIERS, shift: true };

describe("encodeBarKey", () => {
	it.each<[TerminalBarKey, string, string]>([
		["ArrowUp", "\x1b[A", "\x1bOA"],
		["ArrowDown", "\x1b[B", "\x1bOB"],
		["ArrowRight", "\x1b[C", "\x1bOC"],
		["ArrowLeft", "\x1b[D", "\x1bOD"],
	])(
		"encodes %s in normal and application cursor mode",
		(key, normal, application) => {
			expect(encodeBarKey(key, NO_MODIFIERS, false)).toBe(normal);
			expect(encodeBarKey(key, NO_MODIFIERS, true)).toBe(application);
		},
	);

	it.each<[string, TerminalModifiers, string]>([
		["Shift", SHIFT, "\x1b[1;2A"],
		["Alt", ALT, "\x1b[1;3A"],
		["Shift+Alt", { ...SHIFT, alt: true }, "\x1b[1;4A"],
		["Ctrl", CTRL, "\x1b[1;5A"],
		["Ctrl+Shift", { ...CTRL, shift: true }, "\x1b[1;6A"],
		["Ctrl+Alt", { ...CTRL, alt: true }, "\x1b[1;7A"],
		["Ctrl+Alt+Shift", { ctrl: true, alt: true, shift: true }, "\x1b[1;8A"],
	])(
		"encodes %s+Up with a modifier parameter in either cursor mode",
		(_, modifiers, expected) => {
			expect(encodeBarKey("ArrowUp", modifiers, false)).toBe(expected);
			expect(encodeBarKey("ArrowUp", modifiers, true)).toBe(expected);
		},
	);

	it.each<[TerminalBarKey, TerminalModifiers, string]>([
		["Escape", NO_MODIFIERS, "\x1b"],
		["Escape", ALT, "\x1b\x1b"],
		["Tab", NO_MODIFIERS, "\t"],
		["Tab", SHIFT, "\x1b[Z"],
		["Tab", ALT, "\x1b\t"],
		["|", NO_MODIFIERS, "|"],
		["~", NO_MODIFIERS, "~"],
		["/", NO_MODIFIERS, "/"],
		["-", ALT, "\x1b-"],
	])("encodes %j with %j as %j", (key, modifiers, expected) => {
		expect(encodeBarKey(key, modifiers, false)).toBe(expected);
	});
});

describe("applyModifiersToCharacter", () => {
	it.each([
		["a", "\x01"],
		["c", "\x03"],
		["z", "\x1a"],
		["A", "\x01"],
		["Z", "\x1a"],
		["@", "\x00"],
		["[", "\x1b"],
		["\\", "\x1c"],
		["]", "\x1d"],
		["^", "\x1e"],
		["_", "\x1f"],
		["?", "\x7f"],
		[" ", "\x00"],
		["1", "1"],
		["`", "`"],
		["{", "{"],
		["é", "é"],
	])("maps Ctrl+%j to %j", (char, expected) => {
		expect(applyModifiersToCharacter(char, CTRL)).toBe(expected);
	});

	it.each<[string, TerminalModifiers, string]>([
		["x", ALT, "\x1bx"],
		["c", { ...CTRL, alt: true }, "\x1b\x03"],
		["\r", SHIFT, "\x1b\r"],
		["\r", ALT, "\x1b\r"],
		["a", SHIFT, "a"],
		["a", NO_MODIFIERS, "a"],
	])("maps %j with %j to %j", (char, modifiers, expected) => {
		expect(applyModifiersToCharacter(char, modifiers)).toBe(expected);
	});
});
