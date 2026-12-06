import type { FileDiffMetadata } from "@pierre/diffs";
import { render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { WorkspaceAgentRepoChanges } from "#/api/typesGenerated";
import { LocalDiffPanel } from "./LocalDiffPanel";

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
	it("keeps the parsed file of an unchanged patch after a git watch update", () => {
		const props = {
			chatId: "chat-1",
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
		const [kept, changed] = viewerFiles.current;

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

		expect(viewerFiles.current[0]).toBe(kept);
		expect(viewerFiles.current[1]).not.toBe(changed);
	});
});
