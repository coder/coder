import type { FileDiffMetadata } from "@pierre/diffs";
// oxlint-disable-next-line eslint/no-restricted-imports -- This wrapper adds a content-based cache key to each diff.
import { parsePatchFiles } from "@pierre/diffs";
import { getContentCacheKey } from "./diffCacheKey";

// CodeView throws on duplicate item ids, so repeated post-image paths
// collapse to their first occurrence. Exported for tests.
export function dedupeFilesByName(
	files: readonly FileDiffMetadata[],
): FileDiffMetadata[] {
	const seen = new Set<string>();
	const unique: FileDiffMetadata[] = [];
	const duplicates: string[] = [];
	for (const file of files) {
		if (seen.has(file.name)) {
			duplicates.push(file.name);
			continue;
		}
		seen.add(file.name);
		unique.push(file);
	}
	if (duplicates.length > 0) {
		console.warn(
			`Diff lists duplicate file paths; showing the first occurrence of each: ${duplicates.join(", ")}`,
		);
	}
	return unique;
}

// The viewer mutates files when it loads hidden context, cacheKey
// included, so reparseDiffString compares the keys from parse time. The
// key covers the git header too: a file whose hunks are unchanged can
// still have new blob contents outside them.
const parsedPatchKeys = new WeakMap<FileDiffMetadata, string>();

const patchKey = (file: FileDiffMetadata, cacheKey: string): string =>
	JSON.stringify([
		cacheKey,
		file.type,
		file.prevObjectId,
		file.newObjectId,
		file.prevMode,
		file.mode,
	]);

/**
 * Parses a unified or git diff string into per-file metadata; empty input
 * yields []. Each file is keyed by a hash of its own render inputs so
 * unchanged files keep their highlight cache hits.
 */
export function parseDiffString(
	diffString: string | undefined | null,
): FileDiffMetadata[] {
	if (!diffString) return [];
	const files = parsePatchFiles(diffString).flatMap((p) => p.files);
	for (const file of files) {
		parsedPatchKeys.set(file, patchKey(file, stampCacheKey(file)));
	}
	return dedupeFilesByName(files);
}

/**
 * Parses diffString like parseDiffString, but returns the file from
 * previous for each file whose patch, git header included, is
 * unchanged. The viewer then keeps that file's expanded context.
 * Returns previous itself when no file changed.
 */
export function reparseDiffString(
	previous: readonly FileDiffMetadata[],
	diffString: string | undefined,
): readonly FileDiffMetadata[] {
	const previousByName = new Map(previous.map((file) => [file.name, file]));
	const files = parseDiffString(diffString).map((file) => {
		const previousFile = previousByName.get(file.name);
		if (
			previousFile &&
			parsedPatchKeys.get(previousFile) === parsedPatchKeys.get(file)
		) {
			return previousFile;
		}
		return file;
	});
	if (
		files.length === previous.length &&
		files.every((file, i) => file === previous[i])
	) {
		return previous;
	}
	return files;
}

/**
 * Stamps `file.cacheKey` with a hash of the inputs the worker reads when
 * highlighting, and returns it. Callers that mutate a parsed file must
 * restamp it.
 */
export function stampCacheKey(file: FileDiffMetadata): string {
	const key = getContentCacheKey(serializeRenderInputs(file));
	file.cacheKey = key;
	return key;
}

// Everything the renderer walks when building the highlighted AST: equal
// serializations are equal render inputs.
const serializeRenderInputs = (file: FileDiffMetadata): string =>
	JSON.stringify([
		file.name,
		file.prevName,
		file.lang,
		file.hunks,
		file.additionLines,
		file.deletionLines,
	]);
