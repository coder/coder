import {
	type ChatMessage,
	type ChatStatus,
	type ChatToolResultPart,
	type TemplateDraftCheckStatus,
	TemplateDraftCheckStatuses,
} from "#/api/typesGenerated";

/** Mirrors the limit the check tool enforces on the server. */
export const MAX_FAILED_CHECKS = 3;

const CHECK_TOOL = "check_template";

const toolLabels: Record<string, { done: string; failed: string }> = {
	read_template_files: {
		done: "Read the template files",
		failed: "Could not read the template files",
	},
	edit_template_files: {
		done: "Proposed a change",
		failed: "An edit could not be applied",
	},
	[CHECK_TOOL]: { done: "Check passed", failed: "A check was refused" },
};

/** One line of the conversation as the page shows it. */
export type TranscriptEntry = {
	key: string;
	kind: "user" | "assistant" | "tool" | "tool-error";
	text: string;
	/** Lines that explain a failure, such as what Terraform said is wrong. */
	details?: readonly string[];
};

/** How the checks went for the newest prompt. */
export type CheckProgress = {
	failedChecks: number;
	stopped: boolean;
	lastError: string;
	/** The error lines of the import log of the last failed check. */
	lastErrorLogs: readonly string[];
};

/** Check progress of a session in which no check has failed. */
export const NO_CHECK_PROGRESS: CheckProgress = {
	failedChecks: 0,
	stopped: false,
	lastError: "",
	lastErrorLogs: [],
};

type CheckResult = {
	status: TemplateDraftCheckStatus;
	error: string;
	errorLogs: readonly string[];
	failedChecks: number;
	stopped: boolean;
};

const readLines = (value: unknown): readonly string[] =>
	Array.isArray(value)
		? value.filter((line): line is string => typeof line === "string")
		: [];

/** Whether the model is working on the chat. */
export const isChatBusy = (status: ChatStatus | undefined): boolean =>
	status === "running" || status === "interrupting";

const readCheckResult = (result: unknown): CheckResult | undefined => {
	if (typeof result !== "object" || result === null) {
		return undefined;
	}
	const fields: Record<string, unknown> = { ...result };
	const status = TemplateDraftCheckStatuses.find((s) => s === fields.status);
	if (status === undefined) {
		return undefined;
	}
	return {
		status,
		error: typeof fields.error === "string" ? fields.error : "",
		errorLogs: readLines(fields.error_logs),
		failedChecks:
			typeof fields.failed_checks === "number" &&
			Number.isFinite(fields.failed_checks)
				? fields.failed_checks
				: 0,
		stopped: fields.stopped === true,
	};
};

type ToolResultLine = Pick<TranscriptEntry, "kind" | "text" | "details">;

const labelsFor = (name: string) =>
	toolLabels[name] ?? {
		done: name,
		failed: `A call to ${name} was refused`,
	};

const checkResultText = (part: ChatToolResultPart): ToolResultLine => {
	const check = readCheckResult(part.result);
	if (check?.status === "passed") {
		return { kind: "tool", text: "Check passed" };
	}
	return {
		kind: "tool-error",
		text: check?.error ? `Check failed: ${check.error}` : "Check failed",
		details: check?.errorLogs,
	};
};

const toolResultText = (part: ChatToolResultPart): ToolResultLine => {
	const name = part.tool_name ?? "Unknown tool";
	if (part.is_error) {
		return { kind: "tool-error", text: labelsFor(name).failed };
	}
	if (name === CHECK_TOOL) {
		return checkResultText(part);
	}
	return { kind: "tool", text: labelsFor(name).done };
};

/** Turns chat messages, oldest first, into the lines the page shows. */
export const buildTranscript = (
	messages: readonly ChatMessage[],
): TranscriptEntry[] => {
	const entries: TranscriptEntry[] = [];
	for (const message of messages) {
		if (message.role === "system") {
			continue;
		}
		for (const [index, part] of (message.content ?? []).entries()) {
			const key = `${message.id}-${index}`;
			if (part.type === "text" && part.text.trim() !== "") {
				entries.push({
					key,
					kind: message.role === "user" ? "user" : "assistant",
					text: part.text,
				});
			} else if (part.type === "tool-result") {
				entries.push({ key, ...toolResultText(part) });
			}
		}
	}
	return entries;
};

/**
 * Reads how the checks went for the newest prompt from messages that are
 * ordered oldest first. The server counts failed
 * checks per prompt, so only results after the last user message count.
 */
export const readCheckProgress = (
	messages: readonly ChatMessage[],
): CheckProgress => {
	const progress: CheckProgress = { ...NO_CHECK_PROGRESS };
	const lastPrompt = messages.findLastIndex((m) => m.role === "user");
	for (const message of messages.slice(lastPrompt + 1)) {
		for (const part of message.content ?? []) {
			if (
				part.type !== "tool-result" ||
				part.tool_name !== CHECK_TOOL ||
				part.is_error
			) {
				continue;
			}
			const check = readCheckResult(part.result);
			if (check?.status !== "failed") {
				continue;
			}
			progress.failedChecks = Math.max(
				progress.failedChecks + 1,
				check.failedChecks,
			);
			progress.stopped = progress.stopped || check.stopped;
			progress.lastError = check.error;
			progress.lastErrorLogs = check.errorLogs;
		}
	}
	return progress;
};
