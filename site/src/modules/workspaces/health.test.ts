import { describe, expect, it } from "vitest";
import type { WorkspaceAgent, WorkspaceAgentLog } from "#/api/typesGenerated";
import {
	MockWorkspaceAgent,
	MockWorkspaceAgentConnecting,
	MockWorkspaceAgentDisconnected,
	MockWorkspaceAgentLogs,
	MockWorkspaceAgentReady,
	MockWorkspaceAgentStartError,
	MockWorkspaceAgentTimeout,
} from "#/testHelpers/entities";
import {
	agentConnectionMessages,
	BOOTSTRAP_LOG_SOURCE_ID,
	getAgentConnectivityIssues,
	getAgentScriptIssues,
	hasAgentBootstrapFailure,
} from "./health";

function buildAgent(overrides: Partial<WorkspaceAgent>): WorkspaceAgent {
	return {
		...MockWorkspaceAgent,
		...overrides,
	};
}

const mockBootstrapErrorLog: WorkspaceAgentLog = {
	...MockWorkspaceAgentLogs[0],
	source_id: BOOTSTRAP_LOG_SOURCE_ID,
	level: "error",
};

describe("getAgentConnectivityIssues", () => {
	it("returns disconnected issue for a disconnected agent", () => {
		expect(
			getAgentConnectivityIssues(MockWorkspaceAgentDisconnected),
		).toContainEqual(
			expect.objectContaining({
				title: "Workspace agent has disconnected",
				severity: "warning",
				prominent: false,
			}),
		);
	});

	it("returns timeout issue with external logs guidance when no logs arrived", () => {
		expect(
			getAgentConnectivityIssues(MockWorkspaceAgentTimeout),
		).toContainEqual({
			title: agentConnectionMessages.timeout.title,
			detail:
				"No logs have been received from the workspace agent. Verify that the workspace can resolve and reach the Coder access URL (check DNS and firewall rules), has curl or wget installed, and matches the configured OS and architecture.",
			severity: "warning",
			prominent: false,
			showWorkspaceLogsLink: true,
		});
	});

	it("returns standard timeout issue when agent logs are present", () => {
		expect(
			getAgentConnectivityIssues({
				...MockWorkspaceAgentTimeout,
				logs_length: 3,
			}),
		).toContainEqual({
			title: agentConnectionMessages.timeout.title,
			detail: agentConnectionMessages.timeout.detail,
			severity: "warning",
			prominent: false,
			showWorkspaceLogsLink: false,
		});
	});

	it.each([
		{
			name: "Unix architecture mismatch",
			output:
				"ERROR: Failed to execute downloaded agent binary (exit code 126): OS or CPU architecture mismatch.",
			title: "Unsupported OS or architecture",
			detail:
				"The downloaded agent binary could not run on this workspace host. Check the bootstrap script logs below and verify the OS and architecture settings in your template.",
		},
		{
			name: "Windows binary execution failure",
			output:
				"ERROR: Failed to execute downloaded agent binary: OS or CPU architecture mismatch (configured windows/amd64, host PROCESSOR_ARCHITECTURE=ARM64)",
			title: "Unsupported OS or architecture",
			detail:
				"The downloaded agent binary could not run on this workspace host. Check the bootstrap script logs below and verify the OS and architecture settings in your template.",
		},
		{
			name: "noexec directory",
			output: "The directory /tmp/coder.abc123 may be mounted with noexec.",
			title: "Agent binary cannot be executed",
			detail:
				"The workspace blocked executing the downloaded agent binary. Check the bootstrap script logs below and set BINARY_DIR to a writable, executable directory.",
		},
		{
			name: "unexpected binary output",
			output:
				"ERROR: Downloaded agent binary returned unexpected version output",
			title: "Downloaded agent binary is invalid",
			detail:
				"The downloaded agent binary returned unexpected output. Verify that a reverse proxy or authentication gateway is not intercepting agent binary downloads.",
		},
		{
			name: "generic bootstrap error",
			output: "Agent bootstrap script exited with non-zero code (1).",
			title: "Agent bootstrap script failed",
			detail:
				"The agent bootstrap script exited with an error before the agent could connect. Check the bootstrap script logs below for details.",
		},
	])(
		"classifies $name from bootstrap error logs while connecting",
		({ output, title, detail }) => {
			expect(
				getAgentConnectivityIssues(
					{
						...MockWorkspaceAgentConnecting,
						logs_length: 1,
					},
					[{ ...mockBootstrapErrorLog, output }],
				),
			).toEqual([
				{
					title,
					detail,
					severity: "warning",
					prominent: true,
				},
			]);
		},
	);

	it("ignores non-error bootstrap logs and connected agents", () => {
		const mockInfoLogs: WorkspaceAgentLog[] = [
			{
				...mockBootstrapErrorLog,
				level: "info",
				output: "Downloading agent binary",
			},
		];
		expect(
			hasAgentBootstrapFailure(MockWorkspaceAgentConnecting, mockInfoLogs),
		).toBe(false);
		expect(
			getAgentConnectivityIssues(MockWorkspaceAgentConnecting, mockInfoLogs),
		).toContainEqual(
			expect.objectContaining({
				title: agentConnectionMessages.connecting.title,
				severity: "info",
			}),
		);

		const mockArchErrorLogs: WorkspaceAgentLog[] = [
			{
				...mockBootstrapErrorLog,
				output: "OS or CPU architecture mismatch",
			},
		];
		expect(
			hasAgentBootstrapFailure(MockWorkspaceAgentReady, mockArchErrorLogs),
		).toBe(false);
		expect(
			hasAgentBootstrapFailure(
				MockWorkspaceAgentDisconnected,
				mockArchErrorLogs,
			),
		).toBe(false);
		expect(
			getAgentConnectivityIssues(MockWorkspaceAgentReady, mockArchErrorLogs),
		).toEqual([]);
	});

	it("does not return script issues", () => {
		const issues = getAgentConnectivityIssues(MockWorkspaceAgentStartError);
		expect(issues).not.toContainEqual(
			expect.objectContaining({
				title: `"Startup Script" failed`,
			}),
		);
	});

	it("returns empty list for healthy ready connected agent", () => {
		expect(getAgentConnectivityIssues(MockWorkspaceAgentReady)).toEqual([]);
	});

	it("returns connecting issue for a connecting agent", () => {
		expect(
			getAgentConnectivityIssues(
				buildAgent({ status: "connecting", lifecycle_state: "starting" }),
			),
		).toContainEqual(
			expect.objectContaining({
				title: "Workspace agent is connecting",
				severity: "info",
				prominent: false,
			}),
		);
	});

	it("returns shutdown issue for shutdown lifecycle states", () => {
		for (const lifecycle_state of [
			"shutting_down",
			"shutdown_error",
			"shutdown_timeout",
		] as const) {
			expect(
				getAgentConnectivityIssues(buildAgent({ lifecycle_state })),
			).toContainEqual(
				expect.objectContaining({
					title: "Workspace agent is shutting down",
					severity: "info",
				}),
			);
		}
	});
});

describe("getAgentScriptIssues", () => {
	it("returns script issues", () => {
		const issues = getAgentScriptIssues(MockWorkspaceAgentStartError);
		expect(issues).toContainEqual(
			expect.objectContaining({
				title: `"Startup Script" failed`,
				severity: "warning",
				prominent: false,
			}),
		);
		expect(issues).toContainEqual(
			expect.objectContaining({
				title: `"time" is taking longer than expected`,
				severity: "warning",
				prominent: false,
			}),
		);
		expect(issues).toContainEqual(
			expect.objectContaining({
				title: `"pipe" left pipes open`,
				severity: "warning",
				prominent: false,
			}),
		);
	});

	it("does not return issues for skipped or canceled scripts", () => {
		const issues = getAgentScriptIssues(MockWorkspaceAgentStartError);
		expect(issues).not.toContainEqual(
			expect.objectContaining({ title: expect.stringContaining("skipped") }),
		);
		expect(issues).not.toContainEqual(
			expect.objectContaining({ title: expect.stringContaining("canceled") }),
		);
	});

	it("does not return connectivity issues", () => {
		const issues = getAgentScriptIssues(MockWorkspaceAgentDisconnected);
		expect(issues).not.toContainEqual(
			expect.objectContaining({
				title: "Workspace agent has disconnected",
			}),
		);
	});

	it("returns empty list when no scripts failed", () => {
		expect(getAgentScriptIssues(MockWorkspaceAgentReady)).toEqual([]);
	});
});
