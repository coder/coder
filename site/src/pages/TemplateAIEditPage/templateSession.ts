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
};

/** How the checks went for the newest prompt. */
export type CheckProgress = {
	failedChecks: number;
	stopped: boolean;
	lastError: string;
};

type CheckResult = {
	status: TemplateDraftCheckStatus;
	error: string;
	failedChecks: number;
	stopped: boolean;
};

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
		failedChecks:
			typeof fields.failed_checks === "number" &&
			Number.isFinite(fields.failed_checks)
				? fields.failed_checks
				: 0,
		stopped: fields.stopped === true,
	};
};

type ToolResultLine = Pick<TranscriptEntry, "kind" | "text">;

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
	const progress: CheckProgress = {
		failedChecks: 0,
		stopped: false,
		lastError: "",
	};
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
		}
	}
	return progress;
};

export type NotReady = {
	reason: TemplateWritingNotReadyReason;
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

/** Why a chat stopped, in the server's words for the user. */
export type ChatFailure = Pick<ChatError, "message" | "detail">;
