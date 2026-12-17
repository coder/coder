import { CanvasAddon } from "@xterm/addon-canvas";
import { FitAddon } from "@xterm/addon-fit";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { Terminal } from "@xterm/xterm";
import {
	useCallback,
	useEffect,
	useEffectEvent,
	useRef,
	useState,
} from "react";
import type { Websocket } from "websocket-ts";
import { useClipboard } from "#/hooks/useClipboard";
import { DEFAULT_TERMINAL_FONT_SIZE } from "#/theme/constants";
import { isMac } from "#/utils/platform";
import { encodeTerminalPayload } from "#/utils/terminal";
import type { TerminalAppearance, TerminalEvents } from "./types";

const DEFAULT_TERMINAL_FONT_FAMILY = "monospace";
const ESCAPED_CARRIAGE_RETURN = "\x1b\r";

type UseXtermOptions = {
	appearance: TerminalAppearance;
	events: TerminalEvents;
	isVisible: boolean;
};

/**
 * Creates an xterm instance in `wrapperRef` while `isVisible` is true and
 * keeps it fitted to its container. Key handlers created here send input
 * through `websocketRef`, which the connection sets.
 */
export const useXterm = ({
	appearance,
	events,
	isVisible,
}: UseXtermOptions) => {
	const {
		fontFamily = DEFAULT_TERMINAL_FONT_FAMILY,
		fontSize = DEFAULT_TERMINAL_FONT_SIZE,
		renderer,
		backgroundColor,
	} = appearance;
	const wrapperRef = useRef<HTMLDivElement>(null);
	const fitAddonRef = useRef<FitAddon | undefined>(undefined);
	const websocketRef = useRef<Websocket | undefined>(undefined);
	const [terminal, setTerminal] = useState<Terminal>();
	const { copyToClipboard } = useClipboard();
	const handleOpenLink = useEffectEvent((uri: string) => {
		if (events.onOpenLink) {
			events.onOpenLink(uri);
		} else {
			window.open(uri, "_blank", "noopener");
		}
	});
	const handleTitleChange = useEffectEvent((title: string) => {
		events.onTitleChange?.(title);
	});
	const reportTerminalError = useEffectEvent((error: Error) => {
		console.error(error);
		events.onError?.(error);
	});

	const refit = useCallback(() => {
		const fitAddon = fitAddonRef.current;
		if (!fitAddon) {
			return;
		}

		// Fitting a zero-size container clamps the terminal and PTY to the minimum column count.
		const mountNode = wrapperRef.current;
		if (
			!mountNode ||
			mountNode.clientWidth === 0 ||
			mountNode.clientHeight === 0
		) {
			return;
		}

		// We have to fit twice here. It's unknown why, but the
		// first fit will overflow slightly in some scenarios.
		// Applying a second fit resolves this.
		try {
			fitAddon.fit();
			fitAddon.fit();
		} catch {
			// Expected transient fit failure while xterm initializes.
		}
	}, []);

	useEffect(() => {
		if (!isVisible) {
			return;
		}

		const mountNode = wrapperRef.current;
		if (!mountNode) {
			reportTerminalError(new Error("Terminal mount container is unavailable"));
			return;
		}

		const nextTerminal = new Terminal({
			allowProposedApi: true,
			allowTransparency: true,
			// Use the selected terminal font for block element, box drawing,
			// quadrant, and powerline glyphs. xterm's custom glyph renderer helps
			// when fonts lack powerline glyphs, but it changes block and quadrant
			// shapes and breaks TUIs that use them for pixel art, like Claude
			// Code's logo.
			customGlyphs: false,
			disableStdin: false,
			fontFamily,
			fontSize,
			...(backgroundColor ? { theme: { background: backgroundColor } } : {}),
		});

		if (renderer === "webgl") {
			nextTerminal.loadAddon(new WebglAddon());
		} else if (renderer === "canvas") {
			nextTerminal.loadAddon(new CanvasAddon());
		}

		const fitAddon = new FitAddon();
		fitAddonRef.current = fitAddon;
		nextTerminal.loadAddon(fitAddon);
		nextTerminal.loadAddon(new Unicode11Addon());
		nextTerminal.unicode.activeVersion = "11";
		nextTerminal.loadAddon(
			new WebLinksAddon((_, uri) => {
				handleOpenLink(uri);
			}),
		);

		// OSC 52 clipboard support. Programs like tmux send this escape
		// sequence to copy text to the host's system clipboard.
		nextTerminal.parser.registerOscHandler(52, (data) => {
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
				const decoded = new TextDecoder().decode(bytes);
				void copyToClipboard(decoded);
			} catch {
				// Invalid base64; ignore.
				return false;
			}
			return true;
		});

		const copySelection = () => {
			const selection = nextTerminal.getSelection();
			if (selection) {
				copyToClipboard(selection);
			}
		};

		// There is no way to remove this handler, so we must attach it once and
		// rely on a ref to send it to the current socket.
		nextTerminal.attachCustomKeyEventHandler((event) => {
			// Without a live session, let Tab move focus out of the terminal so
			// keyboard users can reach the notice's buttons.
			if (event.key === "Tab" && nextTerminal.options.disableStdin) {
				return false;
			}

			// Make shift+enter send ^[^M (escaped carriage return). Applications
			// typically take this to mean to insert a literal newline.
			if (event.shiftKey && event.key === "Enter") {
				if (event.type === "keydown") {
					websocketRef.current?.send(
						encodeTerminalPayload({ data: ESCAPED_CARRIAGE_RETURN }),
					);
				}
				return false;
			}

			// Make ctrl+shift+c (command+shift+c on macOS) copy the selected text.
			// By default this usually launches the browser dev tools, but users
			// expect this keybinding to copy when in the context of the web terminal.
			if (
				(isMac() ? event.metaKey : event.ctrlKey) &&
				event.shiftKey &&
				event.key === "C"
			) {
				event.preventDefault();
				if (event.type === "keydown") {
					copySelection();
				}
				return false;
			}

			return true;
		});

		// Browsers don't support automatic copy to the X11 primary
		// selection (highlighted text that can be pasted with
		// middle-click). Instead, copy-on-select writes to the
		// system clipboard. This means users can't middle-click
		// paste in the terminal after selecting, but this tradeoff
		// is necessary because web browsers don't expose primary
		// selection APIs. Most web terminal users expect Ctrl+V or
		// right-click paste anyway.
		nextTerminal.onSelectionChange(() => {
			copySelection();
		});

		nextTerminal.onTitleChange(handleTitleChange);

		nextTerminal.open(mountNode);
		refit();

		// The canvas and WebGL renderers keep reusing the fallback glyph drawn
		// before a lazily loaded font arrives, so rebuild their glyph cache.
		const redrawWithLoadedFonts = () => {
			nextTerminal.clearTextureAtlas();
		};
		document.fonts.addEventListener("loadingdone", redrawWithLoadedFonts);

		window.addEventListener("resize", refit);

		const resizeObserver = new ResizeObserver(() => {
			refit();
		});
		resizeObserver.observe(mountNode);

		// oxlint-disable-next-line react-you-might-not-need-an-effect/no-external-store-subscription -- This effect creates the xterm instance; setTerminal exposes it to the effects that drive it.
		setTerminal(nextTerminal);

		return () => {
			document.fonts.removeEventListener("loadingdone", redrawWithLoadedFonts);
			window.removeEventListener("resize", refit);
			resizeObserver.disconnect();
			fitAddonRef.current = undefined;
			setTerminal(undefined);
			// xterm queues its initial viewport synchronization in a timer.
			window.setTimeout(() => nextTerminal.dispose(), 0);
		};
	}, [
		isVisible,
		copyToClipboard,
		refit,
		renderer,
		fontFamily,
		fontSize,
		backgroundColor,
	]);

	useEffect(() => {
		if (!isVisible) {
			return;
		}

		refit();
	}, [isVisible, refit]);

	return { wrapperRef, websocketRef, terminal, refit };
};
