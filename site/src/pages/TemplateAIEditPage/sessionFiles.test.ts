import type { TemplateDraftFileDiff } from "#/api/typesGenerated";
import {
	countChangedLines,
	defaultPath,
	listSessionFiles,
	summarizeCheck,
} from "./sessionFiles";
import { NO_CHECK_PROGRESS } from "./templateSession";

const modified: TemplateDraftFileDiff = {
	path: "main.tf",
	status: "modified",
	before: "a\nb\nc\n",
	after: "a\nB\nc\nd\n",
};

const deleted: TemplateDraftFileDiff = {
	path: "old.tf",
	status: "deleted",
	before: "gone\n",
	after: "",
};

describe("listSessionFiles", () => {
	it("keeps a file the proposal deletes, so the user sees what goes away", () => {
		const files = listSessionFiles({ "main.tf": modified.after }, [
			modified,
			deleted,
		]);

		expect(files).toEqual([
			{ path: "main.tf", value: modified.after, change: modified },
			{ path: "old.tf", value: "", change: deleted },
		]);
	});
});

describe("defaultPath", () => {
	it("opens the first changed file, and main.tf when nothing changed", () => {
		const files = {
			"README.md": "# Readme\n",
			"main.tf": "a\n",
			"z.tf": "z\n",
		};

		expect(defaultPath(listSessionFiles(files, []))).toBe("main.tf");
		expect(
			defaultPath(listSessionFiles(files, [{ ...modified, path: "z.tf" }])),
		).toBe("z.tf");
		expect(defaultPath([])).toBeUndefined();
	});
});

describe("countChangedLines", () => {
	it("counts a changed line as one removed and one added", () => {
		// "b" became "B" and "d" is new.
		expect(countChangedLines(modified)).toEqual({ added: 2, removed: 1 });
	});

	it("counts every line of a deleted file as removed", () => {
		expect(countChangedLines(deleted)).toEqual({ added: 0, removed: 1 });
	});
});

describe("summarizeCheck", () => {
	it("reports the check it is given, not an earlier stop", () => {
		const summary = summarizeCheck(
			{ id: "c", status: "failed", error: "boom", error_logs: ["line"] },
			{ ...NO_CHECK_PROGRESS, stopped: true, lastError: "older" },
		);

		expect(summary).toEqual({
			state: "failed",
			error: "boom",
			errorLogs: ["line"],
		});
	});

	it("shows the stop when the limit dropped the proposal", () => {
		const summary = summarizeCheck(undefined, {
			failedChecks: 3,
			stopped: true,
			lastError: "third error",
			lastErrorLogs: ["why"],
		});

		expect(summary).toEqual({
			state: "stopped",
			error: "third error",
			errorLogs: ["why"],
		});
	});

	it("says nothing was checked otherwise", () => {
		expect(summarizeCheck(undefined, NO_CHECK_PROGRESS).state).toBe("none");
	});
});
