import type {
	TemplateDraftCheck,
	TemplateDraftFileDiff,
} from "#/api/typesGenerated";
import { createFile, type FileTree } from "#/utils/filetree";
import type { CheckProgress } from "./templateSession";

/** One file of the session as the editor shows it. */
export type SessionFile = {
	path: string;
	/** The content with the waiting proposal applied. */
	value: string;
	/** Set when the waiting proposal adds, changes or deletes the file. */
	change?: TemplateDraftFileDiff;
};

/**
 * Lists every file of the draft by path. A file the proposal deletes is not
 * among the draft's current files, so it is added back from the proposal to
 * let the user see what goes away.
 */
export const listSessionFiles = (
	files: Readonly<Record<string, string>>,
	proposal: readonly TemplateDraftFileDiff[],
): SessionFile[] => {
	const changes = new Map(proposal.map((change) => [change.path, change]));
	const paths = new Set([...Object.keys(files), ...changes.keys()]);
	return [...paths].sort().map((path) => {
		const change = changes.get(path);
		return { path, value: files[path] ?? change?.after ?? "", change };
	});
};

export const buildFileTree = (files: readonly SessionFile[]): FileTree => {
	let tree: FileTree = {};
	for (const file of files) {
		tree = createFile(file.path, tree, file.value);
	}
	return tree;
};

/**
 * The file to open when the user has picked none: the first file the
 * proposal changes, so a new proposal is in view, and main.tf otherwise.
 */
export const defaultPath = (
	files: readonly SessionFile[],
): string | undefined => {
	const changed = files.find((file) => file.change !== undefined);
	const main = files.find((file) => file.path === "main.tf");
	return (changed ?? main ?? files[0])?.path;
};

/** Names a proposal, so the editor can tell when a new one arrives. */
export const proposalKey = (
	proposal: readonly TemplateDraftFileDiff[],
): string =>
	proposal.map((change) => `${change.path}:${change.after.length}`).join("|");

/** The line break that ends a file does not start another line. */
const splitLines = (text: string): string[] =>
	text === "" ? [] : text.replace(/\n$/, "").split("\n");

/** Counts the lines a change adds and removes, as a diff summary would. */
export const countChangedLines = (
	change: TemplateDraftFileDiff,
): { added: number; removed: number } => {
	const before = splitLines(change.before);
	const after = splitLines(change.after);
	const remaining = new Map<string, number>();
	for (const line of before) {
		remaining.set(line, (remaining.get(line) ?? 0) + 1);
	}
	let kept = 0;
	for (const line of after) {
		const count = remaining.get(line) ?? 0;
		if (count > 0) {
			remaining.set(line, count - 1);
			kept++;
		}
	}
	return { added: after.length - kept, removed: before.length - kept };
};

/** What the editor says about the import check of the files in view. */
export type CheckSummary = {
	state: "none" | "running" | "passed" | "failed" | "stopped";
	error: string;
	errorLogs: readonly string[];
};

/**
 * Reads the check to show. The check of the waiting proposal comes first.
 * With no proposal, the only check worth showing is the one that reached
 * the limit and made the server drop the proposal.
 */
export const summarizeCheck = (
	proposalCheck: TemplateDraftCheck | undefined,
	checkProgress: CheckProgress,
): CheckSummary => {
	if (proposalCheck !== undefined) {
		return {
			state: proposalCheck.status,
			error: proposalCheck.error ?? "",
			errorLogs: proposalCheck.error_logs ?? [],
		};
	}
	if (checkProgress.stopped) {
		return {
			state: "stopped",
			error: checkProgress.lastError,
			errorLogs: checkProgress.lastErrorLogs,
		};
	}
	return { state: "none", error: "", errorLogs: [] };
};
