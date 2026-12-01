import { createTwoFilesPatch } from "diff";
import { describe, expect, it } from "vitest";
import { parseDiffString } from "./parseDiff";
import { DiffMismatchError, restoreDiffFiles } from "./restoreDiffFiles";

const numberedLines = (count: number, eol = "\n") =>
	Array.from({ length: count }, (_, i) => `line ${i + 1}${eol}`).join("");

const parseChange = (
	name: string,
	oldContents: string,
	newContents: string,
	context = 3,
) => {
	const patch = createTwoFilesPatch(
		`a/${name}`,
		`b/${name}`,
		oldContents,
		newContents,
		undefined,
		undefined,
		{ context },
	);
	const [file] = parseDiffString(`diff --git a/${name} b/${name}\n${patch}`);
	return file;
};

describe("restoreDiffFiles", () => {
	it("rebuilds the old file across hunks and the unchanged lines between them", () => {
		const oldContents = numberedLines(30);
		const newContents = oldContents
			.replace("line 2\n", "LINE 2\n")
			.replace("line 15\n", "LINE 15\nextra\n")
			.replace("line 28\n", "");
		const file = parseChange("src/app.ts", oldContents, newContents);
		expect(file.type).toBe("change");
		expect(file.hunks).toHaveLength(3);
		expect(restoreDiffFiles(file, newContents)).toEqual({
			oldFile: { name: "src/app.ts", contents: oldContents },
			newFile: { name: "src/app.ts", contents: newContents },
		});
	});

	it("names the old file by its previous path for a changed rename", () => {
		const patch = [
			"diff --git a/old.ts b/new.ts",
			"similarity index 90%",
			"rename from old.ts",
			"rename to new.ts",
			"index 1111111..2222222 100644",
			"--- a/old.ts",
			"+++ b/new.ts",
			"@@ -5,3 +5,3 @@",
			" line 5",
			"-line 6",
			"+LINE 6",
			" line 7",
			"",
		].join("\n");
		const [file] = parseDiffString(patch);
		expect(file.type).toBe("rename-changed");
		const newContents = numberedLines(10).replace("line 6\n", "LINE 6\n");

		const files = restoreDiffFiles(file, newContents);

		expect(files.oldFile).toEqual({
			name: "old.ts",
			contents: numberedLines(10),
		});
		expect(files.newFile.name).toBe("new.ts");
	});

	it.each([
		["a pure deletion", (s: string) => s.replace("line 3\nline 4\n", "")],
		["a pure insertion", (s: string) => s.replace("line 3\n", "line 3\nnew\n")],
	])(
		"rebuilds the old file across a zero-count hunk side for %s",
		(_, change) => {
			// Without context lines, a hunk that only deletes or only inserts
			// has a zero-count side, as in `@@ -3,2 +2,0 @@`.
			const oldContents = numberedLines(10);
			const newContents = change(oldContents);
			const file = parseChange("src/app.ts", oldContents, newContents, 0);
			expect(file.hunks).toHaveLength(1);

			const files = restoreDiffFiles(file, newContents);

			expect(files.oldFile?.contents).toBe(oldContents);
		},
	);

	it("keeps a missing final newline on each side", () => {
		const oldContents = numberedLines(10).slice(0, -1);
		const newContents = `${numberedLines(10)}line 11`;
		const file = parseChange("notes.txt", oldContents, newContents);

		const files = restoreDiffFiles(file, newContents);

		expect(files.oldFile?.contents).toBe(oldContents);
	});

	it("keeps CRLF line endings", () => {
		const oldContents = numberedLines(12, "\r\n");
		const newContents = oldContents.replace("line 9\r\n", "LINE 9\r\n");
		const file = parseChange("win.txt", oldContents, newContents);

		const files = restoreDiffFiles(file, newContents);

		expect(files.oldFile?.contents).toBe(oldContents);
	});

	it("matches a CRLF file to a diff that git converted to LF", () => {
		// With core.autocrlf, git diffs the LF form of a CRLF checkout.
		const oldContents = numberedLines(12);
		const newContents = oldContents.replace("line 9\n", "LINE 9\n");
		const file = parseChange("win.txt", oldContents, newContents);

		expect(
			restoreDiffFiles(file, newContents.replaceAll("\n", "\r\n")),
		).toEqual({
			oldFile: { name: "win.txt", contents: oldContents },
			newFile: { name: "win.txt", contents: newContents },
		});
		expect(() =>
			restoreDiffFiles(
				file,
				newContents
					.replace("line 7\n", "line seven\n")
					.replaceAll("\n", "\r\n"),
			),
		).toThrow(DiffMismatchError);
	});

	it.each([
		["a changed line", (s: string) => s.replace("LINE 2\n", "line 2\n")],
		["a shifted hunk", (s: string) => `inserted\n${s}`],
		["a truncated file", (s: string) => s.slice(0, s.indexOf("line 15\n"))],
		["a dropped final newline", (s: string) => s.slice(0, -1)],
	])("rejects contents with %s as out of date", (_, mutate) => {
		const oldContents = numberedLines(20);
		const newContents = oldContents
			.replace("line 2\n", "LINE 2\n")
			.replace("line 19\n", "LINE 19\n");
		const file = parseChange("src/app.ts", oldContents, newContents);

		expect(() => restoreDiffFiles(file, mutate(newContents))).toThrow(
			DiffMismatchError,
		);
	});

	it("rejects a file that ends before a zero-count hunk side", () => {
		// The hunk is `@@ -9,2 +8,0 @@` and has no lines to compare on the
		// new side.
		const file = parseChange(
			"src/app.ts",
			numberedLines(10),
			numberedLines(8),
			0,
		);

		expect(() => restoreDiffFiles(file, numberedLines(5))).toThrow(
			DiffMismatchError,
		);
	});
});
