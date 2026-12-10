import { describe, expect, it } from "vitest";
import {
	WorkspaceAgentStatuses,
	WorkspaceStatuses,
} from "#/api/typesGenerated";
import { getPreviewUnavailableMessage } from "./previewAvailability";

describe("getPreviewUnavailableMessage", () => {
	it("returns undefined only when workspace is running and agent is connected", () => {
		for (const workspaceStatus of WorkspaceStatuses) {
			for (const agentStatus of WorkspaceAgentStatuses) {
				const message = getPreviewUnavailableMessage({
					workspaceStatus,
					agentStatus,
				});
				if (workspaceStatus === "running" && agentStatus === "connected") {
					expect(message).toBeUndefined();
				} else {
					expect(message).toEqual(expect.any(String));
					expect(message?.trim()).not.toBe("");
				}
			}
		}
	});

	it("only mentions reconnecting when the workspace is running and the agent is disconnected", () => {
		for (const workspaceStatus of WorkspaceStatuses) {
			for (const agentStatus of WorkspaceAgentStatuses) {
				const message = getPreviewUnavailableMessage({
					workspaceStatus,
					agentStatus,
				});
				const mentionsReconnect = message?.includes("reconnect") ?? false;
				expect(
					mentionsReconnect,
					`workspace=${workspaceStatus} agent=${agentStatus} -> ${message}`,
				).toBe(workspaceStatus === "running" && agentStatus === "disconnected");
			}
		}
	});

	it("prioritizes workspace state over agent state when workspace is not running", () => {
		for (const workspaceStatus of WorkspaceStatuses) {
			if (workspaceStatus === "running") {
				continue;
			}
			const messages = new Set(
				WorkspaceAgentStatuses.map((agentStatus) =>
					getPreviewUnavailableMessage({ workspaceStatus, agentStatus }),
				),
			);
			expect(
				messages.size,
				`workspace=${workspaceStatus} should produce a consistent workspace-level message`,
			).toBe(1);
			const [message] = messages;
			expect(message).not.toContain("workspace agent");
		}
	});

	it("supports custom subject for port previews", () => {
		expect(
			getPreviewUnavailableMessage({
				workspaceStatus: "stopped",
				agentStatus: "disconnected",
				subject: "Port preview",
			}),
		).toBe("Port preview will be available once the workspace is started.");
		expect(
			getPreviewUnavailableMessage({
				workspaceStatus: "running",
				agentStatus: "disconnected",
				subject: "Port preview",
			}),
		).toBe(
			"Port preview will be available once the workspace agent reconnects.",
		);
	});
});
