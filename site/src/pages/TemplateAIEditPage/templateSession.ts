import {
	type ChatError,
	type ChatMessage,
	type ChatStatus,
	type ChatToolResultPart,
	type TemplateDraftCheckStatus,
	TemplateDraftCheckStatuses,
	type TemplateWritingNotReadyReason,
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

export type NotReady = {
	/**
	 * The server's reason. "experiment_not_enabled" is the page's own: the deployment
	 * runs without the feature, and the server then refuses to say more.
	 */
	reason: TemplateWritingNotReadyReason | "experiment_not_enabled";
	/** The user is able to fix what is missing. */
	canFix: boolean;
};

type NotReadyMessage = {
	title: string;
	detail: string;
	/** Where the user can fix it. Absent when someone else has to. */
	fix?: { to: string; label: string };
};

const ASK_ADMIN = "Ask an administrator to set this up.";

/** What to tell a user who cannot start a template writing session. */
export const describeNotReady = ({
	reason,
	canFix,
}: NotReady): NotReadyMessage => {
	switch (reason) {
		case "experiment_not_enabled":
			return {
				title: "Template writing is not enabled",
				detail: "AI template writing is not enabled on this deployment.",
			};
		case "disabled":
			return {
				title: "Template writing is turned off",
				detail:
					"An administrator turned off AI template writing for this deployment.",
			};
		case "no_provider":
			return {
				title: "No AI provider is set up",
				detail: canFix
					? "Add an AI provider to start writing templates with AI."
					: `Template writing needs an AI provider. ${ASK_ADMIN}`,
				fix: canFix
					? { to: "/ai/settings/providers", label: "Add a provider" }
					: undefined,
			};
		case "no_model":
			return {
				title: "No model is available",
				detail: canFix
					? "Enable a model to start writing templates with AI."
					: `Template writing needs a model you can use. ${ASK_ADMIN}`,
				fix: canFix
					? { to: "/ai/settings/models", label: "Manage models" }
					: undefined,
			};
		case "no_agents_access":
			return {
				title: "You do not have access to Coder Agents",
				detail:
					"Template writing uses Coder Agents. Ask an administrator for access.",
			};
	}
};

/**
 * Why a chat stopped: the server's message for the user and the kind of
 * error. The stored detail is left out, because it holds diagnostics such as
 * the address of the model gateway.
 */
export type ChatFailure = Pick<ChatError, "message" | "kind">;

type StopMessage = {
	title: string;
	reason: string;
	/** What became of the model's work, and what the user can do next. */
	outcome: string;
};

type StoppedChat = {
	chatError: ChatFailure;
	/** A change the model made before it stopped still waits for a decision. */
	hasProposal: boolean;
};

/** What to tell the user about a chat that stopped with an error. */
export const describeStop = ({
	chatError: { message, kind },
	hasProposal,
}: StoppedChat): StopMessage => {
	const kept = hasProposal
		? "The change it made before it stopped is kept. It has not passed a check."
		: "No change was lost.";
	// This stop offers no next prompt: the page may show it before it learns
	// that the user still has no access.
	if (kind === "template_access_lost") {
		return {
			title: "Your last prompt was stopped",
			reason:
				"Your permission to change this template was removed while the model worked.",
			outcome: kept,
		};
	}
	const next = hasProposal
		? "You can accept or reject it, or send another prompt."
		: "You can send another prompt.";
	return {
		title: "The model stopped before it finished",
		reason: message,
		outcome: `${kept} ${next}`,
	};
};
