import {
	type ChatMessage,
	type ChatMessagePart,
	TemplateWritingNotReadyReasons,
} from "#/api/typesGenerated";
import { MockChatMessage } from "#/testHelpers/chatEntities";
import {
	buildTranscript,
	describeNotReady,
	readCheckProgress,
} from "./templateSession";

let nextId = 1;
const message = (
	role: ChatMessage["role"],
	...content: ChatMessagePart[]
): ChatMessage => ({ ...MockChatMessage, id: nextId++, role, content });

const text = (value: string): ChatMessagePart => ({
	type: "text",
	text: value,
});

const checkResult = (result: unknown, isError = false): ChatMessagePart => ({
	type: "tool-result",
	tool_name: "check_template",
	result,
	is_error: isError,
});

const failed = (error: string, failedChecks: number, stopped = false) =>
	checkResult({
		status: "failed",
		error,
		failed_checks: failedChecks,
		stopped,
	});

describe("readCheckProgress", () => {
	it("counts only the failed checks after the newest prompt", () => {
		const progress = readCheckProgress([
			message("user", text("first")),
			message("tool", failed("old error", 1)),
			message("user", text("second")),
			message("tool", failed("missing brace", 1)),
			message("tool", failed("unknown provider", 2)),
		]);

		expect(progress).toEqual({
			failedChecks: 2,
			stopped: false,
			lastError: "unknown provider",
			lastErrorLogs: [],
		});
	});

	it("reports the stop after the last allowed failure", () => {
		const progress = readCheckProgress([
			message("user", text("change it")),
			message("tool", failed("a", 1)),
			message("tool", failed("b", 2)),
			message("tool", failed("c", 3, true)),
		]);

		expect(progress.stopped).toBe(true);
		expect(progress.failedChecks).toBe(3);
	});

	it("ignores passed checks, refused calls and results it cannot read", () => {
		const progress = readCheckProgress([
			message("user", text("change it")),
			message("tool", checkResult({ status: "passed" })),
			message("tool", checkResult({ error: "refused" }, true)),
			message("tool", checkResult("not an object")),
		]);

		expect(progress.failedChecks).toBe(0);
	});
});

describe("error lines of a failed check", () => {
	const failedWithLogs = checkResult({
		status: "failed",
		error: "terraform plan: exit status 1",
		error_logs: ["Error: Unsupported argument", "on main.tf line 26"],
		failed_checks: 1,
		stopped: false,
	});

	it("keeps what Terraform said is wrong beside the failed check", () => {
		const transcript = buildTranscript([message("tool", failedWithLogs)]);

		expect(transcript).toEqual([
			expect.objectContaining({
				kind: "tool-error",
				text: "Check failed: terraform plan: exit status 1",
				details: ["Error: Unsupported argument", "on main.tf line 26"],
			}),
		]);
	});

	it("reports the lines of the last failed check", () => {
		const progress = readCheckProgress([
			message("user", text("go")),
			message("tool", failedWithLogs),
		]);

		expect(progress.lastErrorLogs).toEqual([
			"Error: Unsupported argument",
			"on main.tf line 26",
		]);
	});
});

describe("buildTranscript", () => {
	it("uses the wording of each tool for a refused call", () => {
		const transcript = buildTranscript([
			message("tool", {
				type: "tool-result",
				tool_name: "edit_template_files",
				result: { error: "old_text not found" },
				is_error: true,
			}),
		]);

		expect(transcript[0]?.text).toBe("An edit could not be applied");
	});

	it("keeps prompts, replies and one line per tool result", () => {
		const transcript = buildTranscript([
			message("system", text("guidance")),
			message("user", text("add a disk size parameter")),
			message("tool", {
				type: "tool-result",
				tool_name: "edit_template_files",
				result: {},
			}),
			message("tool", failed("missing brace", 1)),
			message("tool", checkResult({ status: "passed" })),
			message("assistant", text("Done.")),
		]);

		expect(transcript.map(({ kind, text }) => [kind, text])).toEqual([
			["user", "add a disk size parameter"],
			["tool", "Proposed a change"],
			["tool-error", "Check failed: missing brace"],
			["tool", "Check passed"],
			["assistant", "Done."],
		]);
	});
});

describe("describeNotReady", () => {
	it.each(["no_provider", "no_model"] as const)(
		"sends a user who can fix %s to the settings",
		(reason) => {
			expect(describeNotReady({ reason, canFix: true }).fix).toBeDefined();
			expect(describeNotReady({ reason, canFix: false }).fix).toBeUndefined();
		},
	);

	it.each(["disabled", "no_agents_access"] as const)(
		"offers no fix for %s, which only an administrator can change",
		(reason) => {
			expect(describeNotReady({ reason, canFix: true }).fix).toBeUndefined();
		},
	);

	it("gives each reason its own message", () => {
		const titles = TemplateWritingNotReadyReasons.map(
			(reason) => describeNotReady({ reason, canFix: false }).title,
		);

		expect(new Set(titles).size).toBe(TemplateWritingNotReadyReasons.length);
	});
});
