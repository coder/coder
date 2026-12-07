import type { FileDiffMetadata } from "@pierre/diffs";
import { useState } from "react";
import { parseDiffString, reparseDiffString } from "./parseDiff";

/** Preserves expanded metadata for unchanged files while expansion is available. */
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
		// An unchanged patch does not verify lines loaded from the previous head.
		files = parseDiffString(diff);
	} else if (parsed.diff !== diff) {
		files = reparseDiffString(parsed.files, diff);
	}
	setParsed({ diff, canExpand, files });
	return files;
}
