import type { FileDiffMetadata } from "@pierre/diffs";
import { useState } from "react";
import { parseDiffString, reparseDiffString } from "./parseDiff";

/**
 * Returns parsed file metadata. Unchanged patches retain hydrated context on
 * refresh unless `canExpand` changes to false.
 */
export function useParsedDiff(
	diff: string | undefined,
	{ canExpand = true }: { canExpand?: boolean } = {},
) {
	const [parsed, setParsed] = useState<{
		diff: string | undefined;
		canExpand: boolean;
		files: readonly FileDiffMetadata[];
	}>(() => ({ diff, canExpand, files: parseDiffString(diff) }));

	if (parsed.diff === diff && parsed.canExpand === canExpand) {
		return parsed.files;
	}

	let files = parsed.files;
	if (parsed.canExpand && !canExpand) {
		// Without a confirmed remote snapshot, drop previously loaded context
		// even for files whose patch did not change.
		files = parseDiffString(diff);
	} else if (parsed.diff !== diff) {
		files = reparseDiffString(parsed.files, diff);
	}
	setParsed({ diff, canExpand, files });
	return files;
}
