import {
	type FileDiffLoadedFiles,
	type FileDiffMetadata,
	splitWithNewlines,
} from "@pierre/diffs";
import { DetailedError } from "#/api/errors";

/**
 * Rebuilds both sides of a partial diff from the new file's contents. Returns
 * undefined when the contents do not fit the diff.
 */
export const reconstructDiffSides = (
	fileDiff: FileDiffMetadata,
	newContents: string,
): FileDiffLoadedFiles | undefined => {
	const newLines = newContents ? splitWithNewlines(newContents) : [];
	const oldChunks: string[] = [];
	let cursor = 0;

	for (const hunk of fileDiff.hunks) {
		// An empty side is numbered by the line before it.
		const start =
			hunk.additionCount === 0 ? hunk.additionStart : hunk.additionStart - 1;
		const end = start + hunk.additionCount;
		const matches = newLines
			.slice(start, end)
			.every(
				(line, i) =>
					line === fileDiff.additionLines[hunk.additionLineIndex + i],
			);
		if (end > newLines.length || !matches) {
			return undefined;
		}

		oldChunks.push(
			newLines.slice(cursor, start).join(""),
			fileDiff.deletionLines
				.slice(
					hunk.deletionLineIndex,
					hunk.deletionLineIndex + hunk.deletionCount,
				)
				.join(""),
		);
		cursor = end;
	}
	oldChunks.push(newLines.slice(cursor).join(""));

	// Only the last line of a file can lack a newline.
	const joinsLines = oldChunks
		.filter(Boolean)
		.slice(0, -1)
		.some((chunk) => !chunk.endsWith("\n"));
	if (joinsLines) {
		return undefined;
	}

	return {
		oldFile: {
			name: fileDiff.prevName ?? fileDiff.name,
			contents: oldChunks.join(""),
		},
		newFile: { name: fileDiff.name, contents: newContents },
	};
};

/**
 * Rebuilds both sides of a partial diff, ignoring differences in line endings.
 * Throws a user-facing error when the contents do not fit the diff.
 */
export const reconstructDiffSidesOrThrow = (
	file: FileDiffMetadata,
	contents: string,
): FileDiffLoadedFiles => {
	// Git can check out a file with different line endings than its patch.
	const eol = file.additionLines[0]?.endsWith("\r\n") ? "\r\n" : "\n";
	const files =
		reconstructDiffSides(file, contents) ??
		reconstructDiffSides(file, contents.replace(/\r?\n/g, eol));
	if (!files) {
		throw new DetailedError(
			"The file does not match this diff.",
			"Close any open comment, refresh the diff, then try again.",
		);
	}

	return files;
};
