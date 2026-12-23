/** The requested emulator. Ghostty falls back to xterm if it cannot start. */
export type TerminalEmulatorKind = "xterm" | "ghostty";

type Disposable = { dispose: () => void };

/** Appearance and host callbacks shared by both terminal emulators. */
export type TerminalEmulatorOptions = {
	fontFamily: string;
	fontSize: number;
	backgroundColor?: string;
	/** The xterm renderer addon. Ghostty always renders with a 2D canvas. */
	renderer?: string;
	/** Return false to stop the emulator from handling the event, as in xterm. */
	onKey: (event: KeyboardEvent) => boolean;
	onOpenLink: (uri: string) => void;
	/** Called with decoded OSC 52 clipboard writes from the running program. */
	onClipboardWrite: (text: string) => void;
	onSelectionChange: () => void;
};

/** The terminal operations needed by the shared PTY and input handlers. */
export type TerminalEmulator = {
	readonly rows: number;
	readonly cols: number;
	setInputEnabled: (enabled: boolean) => void;
	/** Applies xterm's Windows line wrapping heuristics. Ghostty ignores it. */
	setWindowsMode?: (enabled: boolean) => void;
	write: (data: Uint8Array) => void;
	writeln: (text: string) => void;
	clear: () => void;
	paste: (text: string) => void;
	focus: () => void;
	getSelection: () => string;
	hasSelection: () => boolean;
	onData: (listener: (data: string) => void) => Disposable;
	onResize: (
		listener: (size: { rows: number; cols: number }) => void,
	) => Disposable;
	/**
	 * Fires once after output written with `write` or `writeln` has painted.
	 * Clearing or repainting without new output does not count.
	 */
	onFirstContentPainted: (listener: () => void) => Disposable;
	/** Resizes the grid to fill the mount node. May throw while initializing. */
	fit: () => void;
	dispose: () => void;
};

type SharedOperations = Pick<
	TerminalEmulator,
	| "clear"
	| "paste"
	| "focus"
	| "getSelection"
	| "hasSelection"
	| "onData"
	| "onResize"
>;

/** Keep the native receiver when forwarding operations shared by both emulators. */
export function bindTerminalOperations(
	terminal: SharedOperations,
): SharedOperations {
	return {
		clear: () => terminal.clear(),
		paste: (text) => terminal.paste(text),
		focus: () => terminal.focus(),
		getSelection: () => terminal.getSelection(),
		hasSelection: () => terminal.hasSelection(),
		onData: (listener) => terminal.onData(listener),
		onResize: (listener) => terminal.onResize(listener),
	};
}
