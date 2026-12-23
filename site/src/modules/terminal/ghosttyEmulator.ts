import type * as GhosttyWeb from "ghostty-web";
import type {
	TerminalEmulator,
	TerminalEmulatorOptions,
} from "./terminalEmulator";

/** A loaded ghostty-web module and its compiled WASM instance. */
type GhosttyRuntime = {
	module: typeof GhosttyWeb;
	ghostty: GhosttyWeb.Ghostty;
};

let runtimePromise: Promise<GhosttyRuntime> | undefined;

/**
 * Share one runtime across terminals, retrying failed loads on the next mount.
 * The package embeds its WASM and decodes it without a fetch, so this needs
 * no separate asset and no `connect-src` allowance.
 */
export const loadGhostty = (): Promise<GhosttyRuntime> => {
	runtimePromise ??= import("ghostty-web")
		.then(async (module) => ({
			module,
			ghostty: await module.Ghostty.load(),
		}))
		.catch((error: unknown) => {
			runtimePromise = undefined;
			throw error;
		});
	return runtimePromise;
};

/** Opens a canvas terminal without moving focus away from the active panel. */
export const createGhosttyEmulator = (
	{ module, ghostty }: GhosttyRuntime,
	mountNode: HTMLElement,
	options: TerminalEmulatorOptions,
): TerminalEmulator => {
	// Ghostty makes its parent the focusable, contenteditable terminal element,
	// and FitAddon measures that parent's padding. Give it an element of its
	// own so disposal leaves the mount node untouched.
	const host = document.createElement("div");
	host.className = "size-full overflow-hidden p-1";
	// Match xterm's black default even in light mode, including the padding
	// and any space left over after fitting whole cells.
	const background = options.backgroundColor ?? "#000000";
	host.style.backgroundColor = background;

	const terminal = new module.Terminal({
		ghostty,
		fontFamily: options.fontFamily,
		fontSize: options.fontSize,
		autoFocus: false,
		// Coder copies the selection itself so every copy shares the dashboard's
		// clipboard fallback and error toast.
		copyOnSelect: false,
		// Match xterm's default scrollback per panel in Agents.
		scrollback: 1000,
		theme: { background },
		linkActivation: "click",
		onLinkActivate: options.onOpenLink,
	});

	// Returning true consumes the event in Ghostty, the inverse of xterm.
	terminal.attachCustomKeyEventHandler((event) => !options.onKey(event));
	terminal.onClipboardWrite(options.onClipboardWrite);
	terminal.onSelectionChange(options.onSelectionChange);

	const fitAddon = new module.FitAddon();
	terminal.loadAddon(fitAddon);

	mountNode.append(host);
	try {
		terminal.open(host);
	} catch (error) {
		host.remove();
		terminal.dispose();
		throw error;
	}

	// Writes parse and update the screen synchronously, so counting writes is
	// enough to know whether a render can include output.
	let writeCount = 0;

	return {
		get rows() {
			return terminal.rows;
		},
		get cols() {
			return terminal.cols;
		},
		setInputEnabled: (enabled) => {
			terminal.options.disableStdin = !enabled;
		},
		write: (data) => {
			writeCount++;
			terminal.write(data);
		},
		writeln: (text) => {
			writeCount++;
			terminal.writeln(text);
		},
		clear: () => terminal.clear(),
		paste: (text) => terminal.paste(text),
		focus: () => terminal.focus(),
		getSelection: () => terminal.getSelection(),
		hasSelection: () => terminal.hasSelection(),
		onData: (listener) => terminal.onData(listener),
		onResize: (listener) => terminal.onResize(listener),
		onFirstContentPainted: (listener) => {
			const writesBefore = writeCount;
			const rendered = terminal.onRender(() => {
				if (writeCount === writesBefore) {
					return;
				}
				rendered.dispose();
				listener();
			});
			return rendered;
		},
		fit: () => fitAddon.fit(),
		dispose: () => {
			try {
				terminal.dispose();
			} finally {
				host.remove();
			}
		},
	};
};
