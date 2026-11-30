import {
	type FileDiffLoadedFiles,
	type FileDiffMetadata,
	SPLIT_WITH_NEWLINES,
} from "@pierre/diffs";

/**
 * Thrown when a file no longer matches its patch, for example because the
 * working tree or branch moved after the diff was produced.
 */
export class DiffOutOfDateError extends Error {
	constructor() {
		super("This diff is out of date. Refresh to load the latest changes.");
		this.name = "DiffOutOfDateError";
	}
}

// jsdiff's applyPatch is not used here: when a hunk does not fit at its
// header position it searches nearby lines, so a file that moved since the
// diff was produced still applies. Pinning hunks to their positions needs
// a custom compareLine plus converting FileDiffMetadata to jsdiff's patch
// format, which parsePatchFiles does not keep, and that is more code than
// walking the hunks directly.
/**
 * Returns both sides of a patch-parsed diff given only the new file. Lines
 * outside the hunks are the same on both sides, so the old file is the new
 * file with each hunk reversed. Throws DiffOutOfDateError if the new file
 * does not match the hunks exactly.
 */
export const restoreDiffFiles = (
	fileDiff: FileDiffMetadata,
	newContents: string,
): FileDiffLoadedFiles => {
	// Keeps line terminators, as the patch parser does, so CRLF endings and
	// a missing final newline compare exactly.
	const newLines = newContents.split(SPLIT_WITH_NEWLINES);
	const oldLines: string[] = [];
	// Lines consumed from the new file, and lines written to the old file.
	let newCursor = 0;
	let oldCursor = 0;

	for (const hunk of fileDiff.hunks) {
		// A zero-count side starts after its header line number instead
		// of at it, as in `@@ -3,2 +2,0 @@`.
		const newStart =
			hunk.additionCount === 0 ? hunk.additionStart : hunk.additionStart - 1;
		const oldStart =
			hunk.deletionCount === 0 ? hunk.deletionStart : hunk.deletionStart - 1;
		const gap = newStart - newCursor;
		if (gap < 0 || oldStart - oldCursor !== gap || newStart > newLines.length) {
			throw new DiffOutOfDateError();
		}
		oldLines.push(...newLines.slice(newCursor, newStart));
		newCursor = newStart;
		oldCursor = oldStart;

		for (const content of hunk.hunkContent) {
			const additions =
				content.type === "context" ? content.lines : content.additions;
			for (let i = 0; i < additions; i++) {
				if (
					newLines[newCursor + i] !==
					fileDiff.additionLines[content.additionLineIndex + i]
				) {
					throw new DiffOutOfDateError();
				}
			}
			newCursor += additions;
			const deletions =
				content.type === "context" ? content.lines : content.deletions;
			oldLines.push(
				...fileDiff.deletionLines.slice(
					content.deletionLineIndex,
					content.deletionLineIndex + deletions,
				),
			);
			oldCursor += deletions;
		}
	}
	oldLines.push(...newLines.slice(newCursor));

	return {
		oldFile: {
			name: fileDiff.prevName ?? fileDiff.name,
			contents: oldLines.join(""),
		},
		newFile: { name: fileDiff.name, contents: newContents },
	};
};
