/**
 * Returns true if the current platform is macOS.
 *
 * Note: iPadOS 13+ also reports `navigator.platform === "MacIntel"`. Callers
 * that need to distinguish a real Mac from an iPad should additionally check
 * `navigator.maxTouchPoints` (see `supportsCoderDesktop`).
 */
export function isMac(): boolean {
	return Boolean(navigator.platform.match("Mac"));
}

/**
 * Returns true if the platform's primary shortcut modifier is held: Command
 * on macOS, Control everywhere else.
 */
export function isPrimaryModifierPressed(
	event: Pick<KeyboardEvent, "metaKey" | "ctrlKey">,
): boolean {
	return isMac() ? event.metaKey : event.ctrlKey;
}

/**
 * Returns true if the current platform is Windows.
 */
export function isWindows(): boolean {
	return navigator.platform.startsWith("Win");
}

type IOSNavigator = Navigator & { standalone?: boolean };

/**
 * Returns true when the page runs as an installed app (standalone display
 * mode) instead of in a browser tab. `navigator.standalone` is the iOS flag
 * for Home Screen web apps.
 */
export function isStandaloneDisplayMode(): boolean {
	const nav: IOSNavigator = navigator;
	return (
		matchMedia("(display-mode: standalone)").matches || nav.standalone === true
	);
}

/**
 * Returns true if Coder Desktop is available for the current platform.
 * Coder Desktop currently ships for macOS and Windows only, so we hide the
 * install affordance everywhere else (e.g. Linux). iPadOS masquerades as macOS
 * via `navigator.platform`, so it is excluded using the touchscreen tell.
 */
export function supportsCoderDesktop(): boolean {
	const isIpadOS = isMac() && navigator.maxTouchPoints > 1;
	return (isMac() || isWindows()) && !isIpadOS;
}

/**
 * Returns the platform-appropriate modifier key label: ⌘ on macOS,
 * Ctrl on everything else.
 */
export function getOSKey(): string {
	return isMac() ? "⌘" : "Ctrl";
}

type ShortcutEvent = Pick<
	KeyboardEvent,
	"key" | "ctrlKey" | "metaKey" | "altKey" | "shiftKey"
>;

/**
 * Returns true for Ctrl+V, Cmd+V, or Shift+Insert.
 */
export function isPasteShortcut(event: ShortcutEvent): boolean {
	const key = event.key.toLowerCase();
	return (
		(key === "v" && (event.ctrlKey || event.metaKey) && !event.altKey) ||
		(key === "insert" && event.shiftKey && !event.ctrlKey && !event.metaKey)
	);
}

/**
 * Returns true for Cmd+C without Ctrl or Alt.
 */
export function isMacCopyShortcut(event: ShortcutEvent): boolean {
	const key = event.key.toLowerCase();
	return key === "c" && event.metaKey && !event.ctrlKey && !event.altKey;
}

/**
 * Returns true for Cmd+X without Ctrl or Alt.
 */
export function isMacCutShortcut(event: ShortcutEvent): boolean {
	const key = event.key.toLowerCase();
	return key === "x" && event.metaKey && !event.ctrlKey && !event.altKey;
}
