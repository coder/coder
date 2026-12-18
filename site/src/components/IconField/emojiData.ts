import type { EmojiData } from "@coder/frimousse";
import type { Emoji as EmojibaseEmoji, SkinTone } from "emojibase";
import emojibaseEmojis from "emojibase-data/en/data.json";
import emojibaseMessages from "emojibase-data/en/messages.json";
import capitalize from "lodash/capitalize";
import icons from "#/theme/builtinIcons.json";
import { DEPRECATED_ICONS } from "#/theme/deprecatedIcons";
import { EMOJI_SHEET } from "./emojiSheet";

const COMPONENT_GROUP = 2;
/** Highest Emoji version in the Apple set shipped in static/emojis. */
const MAX_EMOJI_VERSION = 15.1;
/** Emoji up to MAX_EMOJI_VERSION that the Apple set ships no PNG for. */
const UNSHIPPED_EMOJI = new Set([
	"\u2640\uFE0F",
	"\u2642\uFE0F",
	"\u2695\uFE0F",
]);
/** Category index for built-in icons, placed after every Emojibase group. */
export const ICONS_CATEGORY = 100;

const EMOJI_PRESENTATION = /\p{Emoji_Presentation}/u;

/**
 * Returns the static/emojis file name for an emoji, without extension.
 * emoji-datasource names files after the fully-qualified sequence, which
 * has FE0F only after characters that default to text presentation
 * ("263a-fe0f", "1f93c-200d-2642-fe0f"). Emojibase adds FE0F after every
 * character, so drop it where the preceding character is already emoji.
 */
const emojiFile = (emoji: string): string => {
	const chars = Array.from(emoji);
	return chars
		.filter(
			(char, i) =>
				!(char === "\uFE0F" && EMOJI_PRESENTATION.test(chars[i - 1] ?? "")),
		)
		.map((char) => (char.codePointAt(0) ?? 0).toString(16).padStart(4, "0"))
		.join("-");
};

/**
 * Returns the value IconField stores for a picked entry: custom icons are
 * already paths, and Unicode emoji map to their Apple PNG.
 */
export const emojiToValue = (emoji: string): string =>
	emoji.startsWith("/") ? emoji : `/emojis/${emojiFile(emoji)}.png`;

let labelsByValue: Map<string, string> | undefined;

/**
 * Returns the Emojibase name of a picked emoji value, for example
 * "input latin letters" for "/emojis/1f524.png".
 */
export const emojiLabel = (value: string): string | undefined => {
	labelsByValue ??= new Map(
		emojibaseEmojis
			.flatMap((entry) => [entry, ...(entry.skins ?? [])])
			.map((entry) => [emojiToValue(entry.emoji), entry.label]),
	);
	return labelsByValue.get(value);
};

const sheetCells = new Map(
	EMOJI_SHEET.cells
		.split(",")
		.map((file, index): [string, number] => [file, index]),
);

/**
 * Returns the column and row of a Unicode emoji in EMOJI_SHEET, or undefined
 * for custom icons and emoji the sheet does not include.
 */
export const emojiSheetCell = (
	emoji: string,
): { column: number; row: number } | undefined => {
	const index = sheetCells.get(emojiFile(emoji));
	if (index === undefined) {
		return undefined;
	}
	return {
		column: index % EMOJI_SHEET.columns,
		row: Math.floor(index / EMOJI_SHEET.columns),
	};
};

const isShipped = (emoji: { emoji: string; version: number }) =>
	emoji.version <= MAX_EMOJI_VERSION && !UNSHIPPED_EMOJI.has(emoji.emoji);

const singleToneSkin = (
	entry: EmojibaseEmoji,
	tone: SkinTone,
): string | undefined => {
	const skin = entry.skins?.find((s) => s.tone === tone);
	return skin && isShipped(skin) ? skin.emoji : undefined;
};

/** Returns all five single-tone variants, or undefined if any isn't shipped. */
const skinVariants = (
	entry: EmojibaseEmoji,
): EmojiData["skinTones"] | undefined => {
	const light = singleToneSkin(entry, 1);
	const mediumLight = singleToneSkin(entry, 2);
	const medium = singleToneSkin(entry, 3);
	const mediumDark = singleToneSkin(entry, 4);
	const dark = singleToneSkin(entry, 5);
	if (!light || !mediumLight || !medium || !mediumDark || !dark) {
		return undefined;
	}
	return {
		light,
		"medium-light": mediumLight,
		medium,
		"medium-dark": mediumDark,
		dark,
	};
};

const skinToneLabel = (tone: keyof EmojiData["skinTones"]) =>
	emojibaseMessages.skinTones.find((message) => message.key === tone)
		?.message ?? tone;

/**
 * Builds the picker data from bundled Emojibase data, so the picker never
 * fetches from a CDN. Only emoji with a shipped PNG are included. Custom
 * icons are added as entries whose `emoji` is the icon path; the picker
 * draws emoji from EMOJI_SHEET and renders icons as images.
 */
export const buildEmojiData = (): EmojiData => {
	const emojis: EmojiData["emojis"] = [];

	for (const entry of emojibaseEmojis) {
		if (
			entry.group === undefined ||
			entry.group === COMPONENT_GROUP ||
			!isShipped(entry)
		) {
			continue;
		}
		emojis.push({
			emoji: entry.emoji,
			category: entry.group,
			label: entry.label,
			version: entry.version,
			tags: entry.tags ?? [],
			skins: skinVariants(entry),
		});
	}

	for (const icon of icons) {
		for (const source of icon.sources) {
			const file = source.slice("/icon/".length);
			if (DEPRECATED_ICONS.includes(file)) {
				continue;
			}
			emojis.push({
				emoji: source,
				category: ICONS_CATEGORY,
				label: icon.name,
				version: 0,
				tags: [file.replace(/\.[^.]+$/, "")],
			});
		}
	}

	return {
		locale: "en",
		emojis,
		categories: [
			...emojibaseMessages.groups
				.filter((group) => group.order !== COMPONENT_GROUP)
				.map((group) => ({
					index: group.order,
					label: capitalize(group.message),
				})),
			{ index: ICONS_CATEGORY, label: "Icons" },
		],
		skinTones: {
			light: skinToneLabel("light"),
			"medium-light": skinToneLabel("medium-light"),
			medium: skinToneLabel("medium"),
			"medium-dark": skinToneLabel("medium-dark"),
			dark: skinToneLabel("dark"),
		},
	};
};
