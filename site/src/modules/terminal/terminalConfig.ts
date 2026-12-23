import type {
	DeploymentConfig,
	Experiment,
	UserAppearanceSettings,
} from "#/api/typesGenerated";
import {
	DEFAULT_TERMINAL_FONT,
	DEFAULT_TERMINAL_FONT_SIZE,
	terminalFonts,
} from "#/theme/constants";
import type { TerminalEmulatorKind } from "./terminalEmulator";

/** Resolves shared connection and display settings for both terminal surfaces. */
export function getTerminalConfig(
	config: DeploymentConfig | undefined,
	appearance: UserAppearanceSettings | undefined,
	proxyPathAppURL: string | undefined,
	experiments: readonly Experiment[],
) {
	const emulator: TerminalEmulatorKind = experiments.includes("ghostty-web")
		? "ghostty"
		: "xterm";
	return {
		emulator,
		renderer: config?.config?.web_terminal_renderer,
		baseUrl:
			process.env.NODE_ENV !== "development" ? proxyPathAppURL : undefined,
		fontFamily:
			terminalFonts[appearance?.terminal_font || DEFAULT_TERMINAL_FONT],
		fontSize: appearance?.terminal_font_size || DEFAULT_TERMINAL_FONT_SIZE,
	};
}
