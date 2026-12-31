import { afterEach, describe, expect, it, vi } from "vitest";
import {
	isMac,
	isMacCopyShortcut,
	isMacCutShortcut,
	isPasteShortcut,
	isPrimaryModifierPressed,
	isWindows,
	supportsCoderDesktop,
} from "./platform";

const stubPlatform = (platform: string, maxTouchPoints = 0) => {
	vi.stubGlobal("navigator", {
		...navigator,
		platform,
		maxTouchPoints,
	});
};

describe("platform", () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("detects macOS", () => {
		stubPlatform("MacIntel");
		expect(isMac()).toBe(true);
		expect(isWindows()).toBe(false);
		expect(supportsCoderDesktop()).toBe(true);
	});

	it("detects Windows", () => {
		stubPlatform("Win32");
		expect(isWindows()).toBe(true);
		expect(isMac()).toBe(false);
		expect(supportsCoderDesktop()).toBe(true);
	});

	it("treats Linux and other platforms as unsupported", () => {
		stubPlatform("Linux x86_64");
		expect(isMac()).toBe(false);
		expect(isWindows()).toBe(false);
		expect(supportsCoderDesktop()).toBe(false);
	});

	it("excludes iPadOS masquerading as macOS", () => {
		// iPadOS 13+ reports "MacIntel" but exposes a touchscreen.
		stubPlatform("MacIntel", 5);
		expect(isMac()).toBe(true);
		expect(supportsCoderDesktop()).toBe(false);
	});

	it("uses Command as the primary modifier on macOS", () => {
		stubPlatform("MacIntel");
		expect(isPrimaryModifierPressed({ metaKey: true, ctrlKey: false })).toBe(
			true,
		);
		expect(isPrimaryModifierPressed({ metaKey: false, ctrlKey: true })).toBe(
			false,
		);
	});

	it("uses Control as the primary modifier off macOS", () => {
		stubPlatform("Win32");
		expect(isPrimaryModifierPressed({ metaKey: false, ctrlKey: true })).toBe(
			true,
		);
		expect(isPrimaryModifierPressed({ metaKey: true, ctrlKey: false })).toBe(
			false,
		);
	});
});

const keyEvent = (
	key: string,
	modifiers: Partial<
		Pick<KeyboardEvent, "ctrlKey" | "metaKey" | "altKey" | "shiftKey">
	> = {},
) => ({
	key,
	ctrlKey: false,
	metaKey: false,
	altKey: false,
	shiftKey: false,
	...modifiers,
});

describe("isPasteShortcut", () => {
	it.each([
		["Ctrl+V", keyEvent("v", { ctrlKey: true })],
		["Cmd+V", keyEvent("v", { metaKey: true })],
		["Ctrl+Shift+V", keyEvent("V", { ctrlKey: true, shiftKey: true })],
		["Shift+Insert", keyEvent("Insert", { shiftKey: true })],
	])("matches %s", (_, event) => {
		expect(isPasteShortcut(event)).toBe(true);
	});

	it.each([
		["plain V", keyEvent("v")],
		["Ctrl+Alt+V", keyEvent("v", { ctrlKey: true, altKey: true })],
		["plain Insert", keyEvent("Insert")],
		[
			"Ctrl+Shift+Insert",
			keyEvent("Insert", { ctrlKey: true, shiftKey: true }),
		],
		["Ctrl+C", keyEvent("c", { ctrlKey: true })],
	])("ignores %s", (_, event) => {
		expect(isPasteShortcut(event)).toBe(false);
	});
});

describe.each([
	["isMacCopyShortcut", isMacCopyShortcut, "c", "x"],
	["isMacCutShortcut", isMacCutShortcut, "x", "c"],
])("%s", (_, isShortcut, key, otherKey) => {
	it("matches Cmd with the key in either case", () => {
		expect(isShortcut(keyEvent(key, { metaKey: true }))).toBe(true);
		expect(
			isShortcut(
				keyEvent(key.toUpperCase(), { metaKey: true, shiftKey: true }),
			),
		).toBe(true);
	});

	it.each([
		["Ctrl", { ctrlKey: true }],
		["Cmd+Ctrl", { metaKey: true, ctrlKey: true }],
		["Cmd+Alt", { metaKey: true, altKey: true }],
		["no modifier", {}],
	])("ignores %s", (_, modifiers) => {
		expect(isShortcut(keyEvent(key, modifiers))).toBe(false);
	});

	it("ignores Cmd with a different key", () => {
		expect(isShortcut(keyEvent(otherKey, { metaKey: true }))).toBe(false);
	});
});
