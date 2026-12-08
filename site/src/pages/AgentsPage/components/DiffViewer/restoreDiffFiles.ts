import {
	type FileDiffLoadedFiles,
	type FileDiffMetadata,
	SPLIT_WITH_NEWLINES,
} from "@pierre/diffs";
import { DetailedError } from "#/api/errors";

/**
 * Thrown when a file does not match its diff, because the file changed
 * after the diff was produced or because git transformed it.
 */
export class DiffMismatchError extends DetailedError {
	constructor() {
		super(
			"The file does not match this diff.",
			"Refresh to load the latest changes. If that does not help, the repository may use clean filters or textconv drivers, which keep this view from showing hidden lines.",
		);
		this.name = "DiffMismatchError";
	}
}

// Match hunks at their exact positions: jsdiff's applyPatch searches
// nearby lines and can accept a stale file.
/**
 * Reconstructs the old file by reversing the hunks against the new file.
 * The local file endpoint already verifies the returned text. Keep an LF retry
 * for callers without blob verification, including the remote diff viewer.
 */
export const restoreDiffFiles = (
	fileDiff: FileDiffMetadata,
	newContents: string,
	blobVerified = false,
): FileDiffLoadedFiles => {
	try {
		return restoreExact(fileDiff, newContents);
	} catch (error) {
		if (
			blobVerified ||
			!(error instanceof DiffMismatchError) ||
			!newContents.includes("\r\n")
		) {
			throw error;
		}
		return restoreExact(fileDiff, newContents.replaceAll("\r\n", "\n"));
	}
};

const restoreExact = (
	fileDiff: FileDiffMetadata,
	newContents: string,
): FileDiffLoadedFiles => {
	const newLines = newContents.split(SPLIT_WITH_NEWLINES);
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
			throw new DiffMismatchError();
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
					throw new DiffMismatchError();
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
