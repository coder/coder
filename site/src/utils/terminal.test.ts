import { describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { terminalWebsocketUrl } from "./terminal";

describe("terminalWebsocketUrl", () => {
	it("includes the client_session_id query parameter", async () => {
		const url = await terminalWebsocketUrl(
			undefined,
			"reconnect-token",
			"agent-id",
			undefined,
			24,
			80,
			undefined,
			undefined,
			"0123456789abcdef0123456789abcdef",
		);

		const parsed = new URL(url);
		expect(parsed.searchParams.get("client_session_id")).toBe(
			"0123456789abcdef0123456789abcdef",
		);
		expect(parsed.searchParams.get("reconnect")).toBe("reconnect-token");
	});

	it("encodes the agent ID in the URL it signs and returns", async () => {
		const issueToken = vi
			.spyOn(API, "issueReconnectingPTYSignedToken")
			.mockResolvedValue({ signed_token: "token" });
		const url = await terminalWebsocketUrl(
			"https://proxy.example.com",
			"reconnect-token",
			"a/b?c",
			undefined,
			24,
			80,
			undefined,
			undefined,
			"session-id",
		);

		const path = "/api/v2/workspaceagents/a%2Fb%3Fc/pty";
		expect(new URL(url).pathname).toBe(path);
		expect(new URL(issueToken.mock.calls[0][0].url).pathname).toBe(path);
	});
});
