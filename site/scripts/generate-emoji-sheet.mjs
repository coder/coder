/**
 * Replaces static/emojis with the Google Noto emoji images and spritesheet
 * from emoji-datasource-google, and writes the matching cell map that the
 * emoji picker uses to draw each emoji from the sheet.
 *
 * The package is downloaded into a temporary directory instead of being a
 * dependency, because it is large and only this script needs it.
 *
 * The sheet file name includes the vendor and version, because static/emojis
 * is served with immutable caching and a new sheet must not reuse a cached
 * URL.
 *
 * Usage:  node scripts/generate-emoji-sheet.mjs
 * (run by `pnpm update-emojis`)
 */
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
	copyFileSync,
	mkdtempSync,
	readdirSync,
	readFileSync,
	rmSync,
	writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const PACKAGE = "emoji-datasource-google";
const VERSION = "15.1.2";
/** The registry's dist.integrity for PACKAGE@VERSION. */
const INTEGRITY =
	"sha512-RzBMQtclTnSDgjf/QbcNAkgZmA7al3TSnQxKJvZNwdDjOOlYdzBSmkvGYP9ZzHpBS4HBQ8IOQDsueV1YCA64LA==";
/**
 * File names that earlier emoji sets shipped for the non-qualified form of
 * these sequences. Saved icon URLs can still point at them, so they are kept
 * as copies of the fully-qualified image.
 */
const LEGACY_ALIASES = [
	// couple with heart: man, man
	"1f468-200d-2764-200d-1f468.png",
	// kiss: man, man
	"1f468-200d-2764-200d-1f48b-200d-1f468.png",
	// couple with heart: woman, man
	"1f469-200d-2764-200d-1f468.png",
	// couple with heart: woman, woman
	"1f469-200d-2764-200d-1f469.png",
	// kiss: woman, man
	"1f469-200d-2764-200d-1f48b-200d-1f468.png",
	// kiss: woman, woman
	"1f469-200d-2764-200d-1f48b-200d-1f469.png",
];

const siteDir = fileURLToPath(new URL("..", import.meta.url));
const emojisDir = join(siteDir, "static/emojis");
const outputFile = join(siteDir, "src/components/IconField/emojiSheet.ts");

const workDir = mkdtempSync(join(tmpdir(), "emoji-datasource-"));
try {
	const [{ filename }] = JSON.parse(
		execFileSync(
			"npm",
			[
				"pack",
				`${PACKAGE}@${VERSION}`,
				"--json",
				"--pack-destination",
				workDir,
				"--loglevel=error",
			],
			{ encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] },
		),
	);
	const tarball = join(workDir, filename);
	const integrity = `sha512-${createHash("sha512").update(readFileSync(tarball)).digest("base64")}`;
	if (integrity !== INTEGRITY) {
		throw new Error(`${PACKAGE}@${VERSION} has integrity ${integrity}`);
	}
	execFileSync("tar", ["-xzf", tarball, "-C", workDir]);
	generate(join(workDir, "package"));
} finally {
	rmSync(workDir, { recursive: true, force: true });
}

/** @param {string} datasourceDir */
function generate(datasourceDir) {
	const emojis = JSON.parse(
		readFileSync(join(datasourceDir, "emoji.json"), "utf8"),
	);
	const images = emojis.flatMap((emoji) => [
		emoji,
		...Object.values(emoji.skin_variations ?? {}),
	]);
	// img/google/sheets-256 fills cells that lack Google art with other
	// vendors' images, which must not be shipped.
	const missing = images.filter((image) => !image.has_img_google);
	if (missing.length > 0) {
		throw new Error(
			`${PACKAGE} has no Google image for: ${missing.map((image) => image.unified).join(", ")}`,
		);
	}
	const aliases = LEGACY_ALIASES.map((alias) => {
		const image = images.find(
			(candidate) => `${candidate.non_qualified?.toLowerCase()}.png` === alias,
		);
		if (!image) {
			throw new Error(`No ${PACKAGE} image has the non-qualified ${alias}`);
		}
		return { alias, file: image.image };
	});

	const sheetFile = `sheet-google-${VERSION}.png`;
	const sheetPath = join(datasourceDir, "img/google/sheets-256/64.png");
	// Read the sheet size from the PNG header: each cell is 64px plus 1px of
	// padding on every side.
	const CELL_SIZE = 66;
	const header = readFileSync(sheetPath).subarray(16, 24);
	const columns = header.readUInt32BE(0) / CELL_SIZE;
	const rows = header.readUInt32BE(4) / CELL_SIZE;
	if (!Number.isInteger(columns) || !Number.isInteger(rows)) {
		throw new Error(`Unexpected spritesheet size: ${columns}x${rows} cells`);
	}

	const imagesDir = join(datasourceDir, "img/google/64");
	const imageFiles = readdirSync(imagesDir);
	// Saved icon URLs point at these file names, so an update must not drop
	// one. Sheets are excluded because their names change with every update.
	const newFiles = new Set([
		...imageFiles,
		...aliases.map(({ alias }) => alias),
	]);
	const dropped = readdirSync(emojisDir).filter(
		(file) =>
			file.endsWith(".png") && !file.startsWith("sheet-") && !newFiles.has(file),
	);
	if (dropped.length > 0) {
		throw new Error(
			`${PACKAGE}@${VERSION} would remove shipped emoji: ${dropped.join(", ")}`,
		);
	}

	for (const file of readdirSync(emojisDir)) {
		if (file.endsWith(".png")) {
			rmSync(join(emojisDir, file));
		}
	}
	for (const file of imageFiles) {
		copyFileSync(join(imagesDir, file), join(emojisDir, file));
	}
	for (const { alias, file } of aliases) {
		copyFileSync(join(imagesDir, file), join(emojisDir, alias));
	}
	copyFileSync(sheetPath, join(emojisDir, sheetFile));

	const cells = new Array(columns * rows).fill("");
	for (const image of images) {
		cells[image.sheet_y * columns + image.sheet_x] = image.image.replace(
			/\.png$/,
			"",
		);
	}

	writeFileSync(
		outputFile,
		`// Code generated by scripts/generate-emoji-sheet.mjs. DO NOT EDIT.

/**
 * The Google Noto emoji spritesheet in static/emojis, from
 * ${PACKAGE} ${VERSION}. Each cell is a 64px emoji with 1px of
 * padding on every side. \`cells\` lists the static/emojis file name drawn in
 * each cell, row by row, separated by commas; empty cells are empty strings.
 */
export const EMOJI_SHEET = {
	url: "/emojis/${sheetFile}",
	columns: ${columns},
	rows: ${rows},
	cells:
		// Hex code points read as misspelled words.
		// spellchecker:ignore-next-line
		"${cells.join(",")}",
};
`,
	);
}
