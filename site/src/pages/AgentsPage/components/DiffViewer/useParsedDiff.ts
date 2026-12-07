import type { FileDiffMetadata } from "@pierre/diffs";
import { useState } from "react";
import { parseDiffString, reparseDiffString } from "./parseDiff";

/** Preserves expanded metadata for unchanged files across patch updates. */
export function useParsedDiff(diff: string | undefined) {
	const [parsed, setParsed] = useState<{
		diff: string | undefined;
		files: readonly FileDiffMetadata[];
	}>(() => ({ diff, files: parseDiffString(diff) }));

	if (parsed.diff === diff) {
		return parsed.files;
	}

	const files = reparseDiffString(parsed.files, diff);
	setParsed({ diff, files });
	return files;
}
