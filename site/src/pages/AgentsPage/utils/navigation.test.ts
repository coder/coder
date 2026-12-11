import { describe, expect, it } from "vitest";
import {
	buildAgentChatPath,
	buildAgentProjectPath,
	safeBuildAgentChatPath,
} from "./navigation";

describe("buildAgentChatPath", () => {
	it("encodes chat IDs as a path segment", () => {
		expect(buildAgentChatPath({ chatId: "chat/id" })).toBe("/agents/chat%2Fid");
	});
});

describe("buildAgentProjectPath", () => {
	it("encodes project IDs as a path segment", () => {
		expect(buildAgentProjectPath({ projectId: "project/id" })).toBe(
			"/agents/projects/project%2Fid",
		);
	});
});

describe("safeBuildAgentChatPath", () => {
	const chatId = "00000000-0000-4000-8000-000000000001";

	it("returns a path for a UUID chat ID", () => {
		expect(safeBuildAgentChatPath({ chatId })).toBe(`/agents/${chatId}`);
	});

	it("recovers a leading UUID from a malformed chat ID", () => {
		expect(safeBuildAgentChatPath({ chatId: `${chatId}? no` })).toBe(
			`/agents/${chatId}`,
		);
	});

	it("returns null when the chat ID is not a UUID", () => {
		expect(safeBuildAgentChatPath({ chatId: "? no" })).toBeNull();
		expect(safeBuildAgentChatPath({ chatId: "chat/id" })).toBeNull();
		expect(safeBuildAgentChatPath({ chatId: "PENDING" })).toBeNull();
		expect(safeBuildAgentChatPath({ chatId: "PENDING? no" })).toBeNull();
	});
});
