import "@xterm/xterm/css/xterm.css";
import { CanvasAddon } from "@xterm/addon-canvas";
import { FitAddon } from "@xterm/addon-fit";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { Terminal } from "@xterm/xterm";
import type {
	TerminalEmulator,
	TerminalEmulatorOptions,
} from "./terminalEmulator";

/** Opens the default terminal with xterm's configured renderer and addons. */
export const createXtermEmulator = (
	mountNode: HTMLElement,
	options: TerminalEmulatorOptions,
): TerminalEmulator => {
	const terminal = new Terminal({
		allowProposedApi: true,
		allowTransparency: true,
		// Use the selected terminal font for block element, box drawing,
		// quadrant, and powerline glyphs. xterm's custom glyph renderer helps
		// when fonts lack powerline glyphs, but it changes block and quadrant
		// shapes and breaks TUIs that use them for pixel art, like Claude
		// Code's logo.
		customGlyphs: false,
		disableStdin: false,
		fontFamily: options.fontFamily,
		fontSize: options.fontSize,
		...(options.backgroundColor
			? { theme: { background: options.backgroundColor } }
			: {}),
	});

	if (options.renderer === "webgl") {
		terminal.loadAddon(new WebglAddon());
	} else if (options.renderer === "canvas") {
		terminal.loadAddon(new CanvasAddon());
	}

	const fitAddon = new FitAddon();
	terminal.loadAddon(fitAddon);
	terminal.loadAddon(new Unicode11Addon());
	terminal.unicode.activeVersion = "11";
	terminal.loadAddon(
		new WebLinksAddon((_, uri) => {
			options.onOpenLink(uri);
		}),
	);

	// OSC 52 clipboard support. Programs like tmux send this escape
	// sequence to copy text to the host's system clipboard.
	terminal.parser.registerOscHandler(52, (data) => {
		const separatorIndex = data.indexOf(";");
		if (separatorIndex === -1) {
			return false;
		}
		const payload = data.slice(separatorIndex + 1);
		// A "?" payload is a clipboard read query. Responding would
		// require writing back to the PTY, which is not supported.
		if (!payload || payload === "?") {
			return false;
		}
		try {
			const bytes = Uint8Array.from(atob(payload), (c) => c.charCodeAt(0));
			options.onClipboardWrite(new TextDecoder().decode(bytes));
		} catch {
			// Invalid base64; ignore.
			return false;
		}
		return true;
	});

	terminal.attachCustomKeyEventHandler((event) => {
		// Let Tab reach the notice's buttons when there's no live session.
		if (event.key === "Tab" && terminal.options.disableStdin) {
			return false;
		}
		return options.onKey(event);
	});
	terminal.onSelectionChange(options.onSelectionChange);
	terminal.open(mountNode);

	// The canvas and WebGL renderers cache fallback glyphs drawn before a
	// lazily loaded font arrives.
	const redraw = () => terminal.clearTextureAtlas();
	document.fonts.addEventListener("loadingdone", redraw);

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
		setWindowsMode: (enabled) => {
			terminal.options.windowsMode = enabled;
		},
		write: (data) => terminal.write(data),
		writeln: (text) => terminal.writeln(text),
		clear: () => terminal.clear(),
		paste: (text) => terminal.paste(text),
		focus: () => terminal.focus(),
		getSelection: () => terminal.getSelection(),
		hasSelection: () => terminal.hasSelection(),
		onData: (listener) => terminal.onData(listener),
		onResize: (listener) => terminal.onResize(listener),
		onFirstContentPainted: (listener) => {
			let hasParsedOutput = false;
			const writeParsed = terminal.onWriteParsed(() => {
				hasParsedOutput = true;
			});
			// onWriteParsed fires before xterm paints; gate on the next onRender
			// so pixels are present. clear() and refreshes fire onRender without
			// a parse and are intentionally ignored.
			const rendered = terminal.onRender(() => {
				if (!hasParsedOutput) {
					return;
				}
				writeParsed.dispose();
				rendered.dispose();
				listener();
			});
			return {
				dispose: () => {
					writeParsed.dispose();
					rendered.dispose();
				},
			};
		},
		fit: () => {
			// We have to fit twice here. It's unknown why, but the
			// first fit will overflow slightly in some scenarios.
			// Applying a second fit resolves this.
			fitAddon.fit();
			fitAddon.fit();
		},
		dispose: () => {
			document.fonts.removeEventListener("loadingdone", redraw);
			// xterm queues its initial viewport synchronization in a timer.
			window.setTimeout(() => terminal.dispose(), 0);
		},
	};
};
