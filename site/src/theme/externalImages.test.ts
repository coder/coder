import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
	defaultParametersForBuiltinIcons,
	forDarkThemes,
	forLightThemes,
	getExternalImageStylesFromUrl,
	parseImageParameters,
} from "./externalImages";

describe("externalImage parameters", () => {
	test("default parameters", () => {
		// Correctly selects default
		const widgetsStyles = getExternalImageStylesFromUrl(
			forDarkThemes,
			"/icon/widgets.svg",
		);
		expect(widgetsStyles).toBe(forDarkThemes.monochrome);

		// Allows overrides
		const overrideStyles = getExternalImageStylesFromUrl(
			forDarkThemes,
			"/icon/widgets.svg?fullcolor",
		);
		expect(overrideStyles).toBe(forDarkThemes.fullcolor);

		// Not actually a built-in
		const someoneElsesWidgetsStyles = getExternalImageStylesFromUrl(
			forDarkThemes,
			"https://example.com/icon/widgets.svg",
		);
		expect(someoneElsesWidgetsStyles).toBeUndefined();
	});

	test("incomplete or invalid URLs return no styles", () => {
		// A user typing a URL produces invalid intermediate values that
		// new URL() would throw on. These must not crash.
		for (const value of ["https:", "http:/", "://", "not a url"]) {
			expect(
				getExternalImageStylesFromUrl(forDarkThemes, value),
			).toBeUndefined();
		}
	});

	test("blackWithColor brightness", () => {
		const tryCase = (params: string) =>
			parseImageParameters(forDarkThemes, params);

		const withDecimalValue = tryCase("?blackWithColor&brightness=1.5");
		expect(withDecimalValue?.filter).toBe(
			"invert(1) hue-rotate(180deg) brightness(1.5)",
		);

		const withPercentageValue = tryCase("?blackWithColor&brightness=150%");
		expect(withPercentageValue?.filter).toBe(
			"invert(1) hue-rotate(180deg) brightness(150%)",
		);

		// Sketchy `brightness` value will be ignored.
		const niceTry = tryCase(
			"?blackWithColor&brightness=</style><script>alert('leet hacking');</script>",
		);
		expect(niceTry?.filter).toBe("invert(1) hue-rotate(180deg)");

		const withLightTheme = parseImageParameters(
			forLightThemes,
			"?blackWithColor&brightness=1.5",
		);
		expect(withLightTheme).toBeUndefined();
	});

	test("whiteWithColor brightness", () => {
		const tryCase = (params: string) =>
			parseImageParameters(forLightThemes, params);

		const withDecimalValue = tryCase("?whiteWithColor&brightness=1.5");
		expect(withDecimalValue?.filter).toBe(
			"invert(1) hue-rotate(180deg) brightness(1.5)",
		);

		const withPercentageValue = tryCase("?whiteWithColor&brightness=150%");
		expect(withPercentageValue?.filter).toBe(
			"invert(1) hue-rotate(180deg) brightness(150%)",
		);

		// Sketchy `brightness` value will be ignored.
		const niceTry = tryCase(
			"?whiteWithColor&brightness=</style><script>alert('leet hacking');</script>",
		);
		expect(niceTry?.filter).toBe("invert(1) hue-rotate(180deg)");

		const withDarkTheme = parseImageParameters(
			forDarkThemes,
			"?whiteWithColor&brightness=1.5",
		);
		expect(withDarkTheme).toBeUndefined();
	});
});

// The OAuth2 consent page is a Go template that cannot import this module, so
// it keeps its own copy of the built-in icon modes.
test("OAuth2 consent page mirrors the built-in icon modes", () => {
	const moduleDir = path.dirname(fileURLToPath(import.meta.url));
	const html = fs.readFileSync(
		path.resolve(moduleDir, "../../static/oauth2allow.html"),
		"utf8",
	);
	const block = html.match(/var builtinIconModes = \{([^}]*)\};/);
	expect(block).not.toBeNull();
	const entries = [
		...(block?.[1] ?? "").matchAll(/"([^"]+)":\s*"([^"]+)"/g),
	].map((m) => [m[1], m[2]]);
	expect(entries).toEqual([...defaultParametersForBuiltinIcons]);
});
