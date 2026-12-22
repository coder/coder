import { createTwoFilesPatch } from "diff";
import { describe, expect, it } from "vitest";
import { parseDiffString } from "./parseDiff";
import { reconstructDiffSides } from "./reconstructDiffSides";

const numberedLines = (count: number, eol = "\n") =>
	Array.from({ length: count }, (_, i) => `line ${i + 1}${eol}`).join("");

const parseChange = (
	oldContents: string,
	newContents: string,
	{ oldName = "file.txt", context = 3 } = {},
) => {
	const patch = createTwoFilesPatch(
		`a/${oldName}`,
		"b/file.txt",
		oldContents,
		newContents,
		undefined,
		undefined,
		{ context },
	);
	const [file] = parseDiffString(
		[
			`diff --git a/${oldName} b/file.txt`,
			...(oldName === "file.txt"
				? []
				: [
						"similarity index 90%",
						`rename from ${oldName}`,
						"rename to file.txt",
					]),
			patch,
		].join("\n"),
	);

	return file;
};

const original = numberedLines(30);
const changed = original
	.replace("line 2\n", "LINE 2\n")
	.replace("line 15\n", "LINE 15\nextra\n")
	.replace("line 28\n", "");

describe("reconstructDiffSides", () => {
	it.each([
		{ name: "several hunks", before: original, after: changed },
		{
			name: "a renamed file",
			before: original,
			after: changed,
			oldName: "old.txt",
		},
		{
			name: "an insertion without context",
			before: original,
			after: original.replace("line 3\n", "line 3\nnew\n"),
			context: 0,
		},
		{
			name: "a deletion without context",
			before: original,
			after: original.replace("line 3\nline 4\n", ""),
			context: 0,
		},
		{ name: "an emptied file", before: original, after: "" },
		{
			name: "missing final newlines",
			before: original.trimEnd(),
			after: `${original}line 31`,
		},
		{
			name: "CRLF line endings",
			before: numberedLines(12, "\r\n"),
			after: numberedLines(12, "\r\n").replace("line 9", "LINE 9"),
		},
	])(
		"restores both sides of $name",
		({ before, after, oldName = "file.txt", context }) => {
			const file = parseChange(before, after, { oldName, context });

			expect(reconstructDiffSides(file, after)).toEqual({
				oldFile: { name: oldName, contents: before },
				newFile: { name: "file.txt", contents: after },
			});
		},
	);

	it.each([
		["a visible line changed", changed.replace("LINE 2\n", "line 2\n")],
		["its lines shifted", `inserted\n${changed}`],
		["it was truncated", changed.slice(0, changed.indexOf("line 27\n"))],
		["its line endings differ", changed.replaceAll("\n", "\r\n")],
	])("rejects a file when %s", (_, contents) => {
		const file = parseChange(original, changed);

		expect(reconstructDiffSides(file, contents)).toBeUndefined();
	});

	it("rejects lines appended after the old file's unterminated last line", () => {
		const file = parseChange("first\nold", "first\nnew\n");

		expect(
			reconstructDiffSides(file, "first\nnew\nappended\n"),
		).toBeUndefined();
	});
});
