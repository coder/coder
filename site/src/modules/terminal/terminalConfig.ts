import { useQuery } from "react-query";
import { deploymentConfig } from "#/api/queries/deployment";
import { appearanceSettings } from "#/api/queries/users";
import { useEmbeddedMetadata } from "#/hooks/useEmbeddedMetadata";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	DEFAULT_TERMINAL_FONT,
	DEFAULT_TERMINAL_FONT_SIZE,
	terminalFonts,
} from "#/theme/constants";
import type { TerminalEmulatorKind } from "./terminalEmulator";

/** Resolves shared connection and display settings for both terminal surfaces. */
export function useTerminalConfig(proxyPathAppURL: string) {
	const { experiments } = useDashboard();
	const { metadata } = useEmbeddedMetadata();
	const config = useQuery(deploymentConfig());
	const appearance = useQuery(appearanceSettings(metadata.userAppearance));
	const emulator: TerminalEmulatorKind = experiments.includes("ghostty-web")
		? "ghostty"
		: "xterm";
	return {
		emulator,
		// Avoid opening a throwaway emulator with temporary font and renderer defaults.
		isReady: !config.isLoading && !appearance.isLoading,
		renderer: config.data?.config?.web_terminal_renderer,
		baseUrl:
			process.env.NODE_ENV !== "development" ? proxyPathAppURL : undefined,
		fontFamily:
			terminalFonts[appearance.data?.terminal_font || DEFAULT_TERMINAL_FONT],
		fontSize: appearance.data?.terminal_font_size || DEFAULT_TERMINAL_FONT_SIZE,
	};
}
