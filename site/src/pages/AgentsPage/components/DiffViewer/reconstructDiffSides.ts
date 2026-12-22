import {
	type FileDiffLoadedFiles,
	type FileDiffMetadata,
	splitWithNewlines,
} from "@pierre/diffs";

/**
 * Rebuilds both sides of a partial diff from the new file's contents. Returns
 * undefined when the contents do not match the lines shown in the diff.
 */
export const reconstructDiffSides = (
	fileDiff: FileDiffMetadata,
	newContents: string,
): FileDiffLoadedFiles | undefined => {
	const newLines = newContents ? splitWithNewlines(newContents) : [];
	let oldContents = "";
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

		oldContents += newLines.slice(cursor, start).join("");
		oldContents += fileDiff.deletionLines
			.slice(
				hunk.deletionLineIndex,
				hunk.deletionLineIndex + hunk.deletionCount,
			)
			.join("");
		cursor = end;
	}

	// Only the last line of a file can lack a newline, so no line can follow it.
	const endsMidLine = oldContents !== "" && !oldContents.endsWith("\n");
	if (endsMidLine && cursor < newLines.length) {
		return undefined;
	}
	oldContents += newLines.slice(cursor).join("");

	return {
		oldFile: {
			name: fileDiff.prevName ?? fileDiff.name,
			contents: oldContents,
		},
		newFile: { name: fileDiff.name, contents: newContents },
	};
};
