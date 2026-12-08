import { type FileDiffMetadata, hydratePartialDiff } from "@pierre/diffs";
import { render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { WorkspaceAgentRepoChanges } from "#/api/typesGenerated";
import { LocalDiffPanel } from "./LocalDiffPanel";
import { restoreDiffFiles } from "./restoreDiffFiles";

const viewerFiles = vi.hoisted(() => ({
	current: [] as readonly FileDiffMetadata[],
}));
vi.mock("../DiffViewer/CommentableDiffViewer", () => ({
	CommentableDiffViewer: ({
		parsedFiles,
	}: {
		parsedFiles: readonly FileDiffMetadata[];
	}) => {
		viewerFiles.current = parsedFiles;
		return null;
	},
}));

const filePatch = (name: string, line: string) =>
	[
		`diff --git a/${name} b/${name}`,
		`--- a/${name}`,
		`+++ b/${name}`,
		"@@ -1,1 +1,1 @@",
		"-old",
		`+${line}`,
	].join("\n");

const repo = (unifiedDiff: string): WorkspaceAgentRepoChanges => ({
	repo_root: "/home/coder/project",
	branch: "main",
	unified_diff: unifiedDiff,
});

describe("LocalDiffPanel", () => {
	it("keeps expanded context for unchanged files after a git watch update", () => {
		const props = {
			getFileQuery: () => ({
				queryKey: ["local-diff-file"],
				queryFn: async () => ({ contents: "" }),
			}),
			isExpanded: false,
			diffStyle: "unified" as const,
			chatInputRef: { current: null },
		};
		const { rerender } = render(
			<LocalDiffPanel
				{...props}
				repo={repo(
					[filePatch("kept.ts", "same"), filePatch("changed.ts", "a")].join(
						"\n",
					),
				)}
			/>,
		);
		const [kept] = viewerFiles.current;
		const files = restoreDiffFiles(kept, "same\nexpanded context\n");
		hydratePartialDiff("merge", kept, files);

		rerender(
			<LocalDiffPanel
				{...props}
				repo={repo(
					[filePatch("kept.ts", "same"), filePatch("changed.ts", "b")].join(
						"\n",
					),
				)}
			/>,
		);

		const [updatedKept, updatedChanged] = viewerFiles.current;
		expect(updatedKept.additionLines).toContain("expanded context\n");
		expect(updatedChanged.additionLines.join("").trimEnd()).toBe("b");
		// CodeView also uses the file reference to finish in-flight expansion.
		expect(updatedKept).toBe(kept);
	});
});
