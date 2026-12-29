import icons from "./builtinIcons.json";
import emojiDescriptions from "./emojiDescriptionsGenerated.json";
import { normalizeEmojiCode } from "./normalizeEmojiCode.mjs";

const iconDescriptions = new Map(
	icons.flatMap((icon) =>
		icon.sources.map((src) => [src, icon.description] as const),
	),
);
const emojiDescriptionsByCode = new Map(Object.entries(emojiDescriptions));
/** Matches an emoji image path, without query or fragment, by code point. */
const EMOJI_PATH_PATTERN = /^\/emojis\/([0-9a-f-]+)\.png$/;

/**
 * Describes a built-in, root-relative asset URL, or returns undefined if unknown.
 * Callers decide whether the image is informative or decorative in their context.
 */
export function getBuiltinImageDescription(
	src: string | undefined,
): string | undefined {
	if (!src) {
		return undefined;
	}
	const path = src.split(/[?#]/)[0];
	const icon = iconDescriptions.get(path);
	if (icon) {
		return icon;
	}
	const emoji = EMOJI_PATH_PATTERN.exec(path);
	return emoji
		? emojiDescriptionsByCode.get(normalizeEmojiCode(emoji[1]))
		: undefined;
}

/**
 * Busts /emojis/*.png copies that older servers cached as immutable for a
 * year. The server now revalidates emoji with ETags, so this never changes.
 */
const EMOJI_ARTWORK_VERSION = "noto";

/**
 * Returns the URL to render for a saved image source. Emoji images get the
 * current artwork version; every other source is returned unchanged.
 */
export function getBuiltinImageRenderSrc(
	src: string | undefined,
): string | undefined {
	if (!src || !EMOJI_PATH_PATTERN.test(src.split(/[?#]/)[0])) {
		return src;
	}
	const hashIndex = src.indexOf("#");
	const beforeHash = hashIndex === -1 ? src : src.slice(0, hashIndex);
	const hash = hashIndex === -1 ? "" : src.slice(hashIndex);
	const separator = beforeHash.includes("?") ? "&" : "?";
	return `${beforeHash}${separator}v=${EMOJI_ARTWORK_VERSION}${hash}`;
}
