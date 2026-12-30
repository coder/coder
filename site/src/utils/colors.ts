import { hex } from "color-convert";

/**
 * Does not support shorthand hex strings (e.g., #fff), just to maximize
 * compatibility with server, which also doesn't support shorthand
 */
const hexMatcher = /^#[0-9A-Fa-f]{6}$/;

/**
 * Determines whether a string is a hex color string. Returns false for
 * shorthand hex strings.
 *
 * Mainly here to validate input before sending it to the server.
 */
export function isHexColor(input: string): boolean {
	// Length check isn't necessary; it's just an fast way to validate before
	// kicking things off to the slower regex check
	return input.length === 7 && hexMatcher.test(input);
}

/**
 * Regex written and tested via Regex101. This doesn't catch every invalid HSL
 * string and still requires some other checks, but it can do a lot by itself.
 *
 * Setup:
 * - Supports capture groups for all three numeric values. Regex tries to fail
 *   the input as quickly as possible.
 * - Regex is all-or-nothing – there is some tolerance for extra spaces, but
 *   this regex will fail any string that is missing any part of the format.
 * - String is case-insensitive
 * - String must start with HSL and have both parentheses
 * - All three numeric values must be comma-delimited
 * - Hue can be 1-3 digits. Rightmost digit (if it exists) can only be 1-3;
 *   other digits have no constraints. The degree unit ("deg") is optional
 * - Both saturation and luminosity can be 1-3 digits. Rightmost digit (if it
 *   exists) can only ever be 1. Other digits have no constraints.
 */
const hslMatcher =
	/^hsl\(((?:[1-3]?\d)?\d)(?:deg)?, *((?:1?\d)?\d)%, *((?:1?\d)?\d)%\)$/i;

export function isHslColor(input: string): boolean {
	const [, hue, sat, lum] = hslMatcher.exec(input) ?? [];
	if (hue === undefined || sat === undefined || lum === undefined) {
		return false;
	}

	const hueN = Number(hue);
	if (!Number.isInteger(hueN) || hueN < 0 || hueN > 359) {
		return false;
	}

	const satN = Number(sat);
	if (!Number.isInteger(satN) || satN < 0 || satN > 100) {
		return false;
	}

	const lumN = Number(lum);
	if (!Number.isInteger(lumN) || lumN < 0 || lumN > 100) {
		return false;
	}

	return true;
}

export const readableForegroundColor = (backgroundColor: string): string => {
	const rgb = hex.rgb(backgroundColor);

	// Logic taken from here:
	// https://github.com/casesandberg/react-color/blob/bc9a0e1dc5d11b06c511a8e02a95bd85c7129f4b/src/helpers/color.js#L56
	// to be consistent with the color-picker label.
	const yiq = (rgb[0] * 299 + rgb[1] * 587 + rgb[2] * 114) / 1000;
	return yiq >= 128 ? "#000" : "#fff";
};

const relativeLuminance = ([r, g, b]: readonly number[]): number => {
	const channel = (value: number) => {
		const c = value / 255;
		return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
	};
	return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b);
};

/**
 * Returns `preferred` when text in the readable foreground color at that
 * opacity keeps the WCAG AA 4.5:1 contrast ratio on `backgroundColor`, and
 * 1 otherwise. Mid-tone backgrounds need full-opacity text to stay readable.
 */
export const readableForegroundOpacity = (
	backgroundColor: string,
	preferred: number,
): number => {
	const background = hex.rgb(backgroundColor);
	const foreground = hex.rgb(readableForegroundColor(backgroundColor));
	const blended = foreground.map(
		(value, i) => value * preferred + background[i] * (1 - preferred),
	);
	const [lighter, darker] = [
		relativeLuminance(blended),
		relativeLuminance(background),
	].sort((a, b) => b - a);
	return (lighter + 0.05) / (darker + 0.05) >= 4.5 ? preferred : 1;
};
