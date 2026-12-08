import {
	type FileDiffLoadedFiles,
	type FileDiffMetadata,
	SPLIT_WITH_NEWLINES,
} from "@pierre/diffs";
import { DetailedError } from "#/api/errors";

const diffMismatch = () =>
	new DetailedError(
		"The file does not match this diff.",
		"The diff could not be applied to the file contents. Refresh to load the latest changes.",
	);

/** Reverses the hunks at their exact positions against the complete new file. */
export const restoreDiffFiles = (
	fileDiff: FileDiffMetadata,
	newContents: string,
): FileDiffLoadedFiles => {
	const newLines = newContents ? newContents.split(SPLIT_WITH_NEWLINES) : [];
	const oldLines: string[] = [];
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
			throw diffMismatch();
		}
		// Spreading a large slice into push can throw a RangeError.
		for (let i = newCursor; i < newStart; i++) {
			oldLines.push(newLines[i]);
		}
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
					throw diffMismatch();
				}
			}
			newCursor += additions;
			const deletions =
				content.type === "context" ? content.lines : content.deletions;
			for (let i = 0; i < deletions; i++) {
				oldLines.push(fileDiff.deletionLines[content.deletionLineIndex + i]);
			}
			oldCursor += deletions;
		}
	}
	for (let i = newCursor; i < newLines.length; i++) {
		oldLines.push(newLines[i]);
	}

	return {
		oldFile: {
			name: fileDiff.prevName ?? fileDiff.name,
			contents: oldLines.join(""),
		},
		newFile: { name: fileDiff.name, contents: newContents },
	};
};
