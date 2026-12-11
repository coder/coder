import type { WorkspaceAgent, WorkspaceAgentLog } from "#/api/typesGenerated";

/**
 * Matches `agentsdk.BootstrapLogSourceID` on the server, identifying
 * pre-connection diagnostics reported by the agent bootstrap script.
 */
export const BOOTSTRAP_LOG_SOURCE_ID = "9f4e2a1c-6b3d-4e8a-9c1f-2d7b8e5a3f10";

/**
 * Canonical messages for startup and shutdown script issues.
 * Used by the per-agent-row tooltips in AgentStatus; the
 * start-related entries are also shared with per-agent health
 * classification in getAgentScriptIssues.
 */
export const agentScriptMessages = {
	start_error: {
		title: "Startup script failed",
		detail:
			"A startup script exited with an error. Check the agent logs for details.",
	},
	start_timeout: {
		title: "Startup script is taking longer than expected",
		detail:
			"A startup script has exceeded the expected time. Check the agent logs for details.",
	},
	shutdown_error: {
		title: "Shutdown script failed",
		detail:
			"A shutdown script exited with an error. Check the agent logs for details.",
	},
	shutdown_timeout: {
		title: "Shutdown script is taking longer than expected",
		detail:
			"A shutdown script has exceeded the expected time. Check the agent logs for details.",
	},
} as const;

/**
 * Canonical messages for agent connection issues (the agent
 * process connecting to the Coder control plane).
 */
export const agentConnectionMessages = {
	connecting: {
		title: "Workspace agent is connecting",
		detail:
			"The workspace agent has not connected yet. Wait for it to connect or check the logs if it does not.",
	},
	timeout: {
		title: "Agent is taking longer than expected to connect",
		detail:
			"Continue to wait and check the log output for errors. If agents do not connect, try restarting the workspace.",
	},
	disconnected: {
		title: "Workspace agent has disconnected",
		detail:
			"Check the log output for errors. If agents do not reconnect, try restarting the workspace.",
	},
} as const;

type AgentAlertDocsLink = {
	label: string;
	path: string;
};

type AgentHealthIssue = {
	title: string;
	detail: string;
	severity: "info" | "warning";
	// Whether the alert should be visually prominent. Usually true for
	// warnings, but connection timeout and startup timeout are
	// exceptions (warning severity without prominent styling).
	prominent: boolean;
	secondaryDocsLink?: AgentAlertDocsLink;
};

function getBootstrapErrorOutputs(
	agent: WorkspaceAgent,
	logs: readonly WorkspaceAgentLog[],
): string[] {
	if (agent.status !== "connecting" && agent.status !== "timeout") {
		return [];
	}
	return logs
		.filter(
			(log) =>
				log.source_id === BOOTSTRAP_LOG_SOURCE_ID && log.level === "error",
		)
		.map((log) => log.output);
}

/**
 * Reports whether an agent that has not yet connected has recorded
 * bootstrap error logs under `BOOTSTRAP_LOG_SOURCE_ID`.
 */
export function hasAgentBootstrapFailure(
	agent: WorkspaceAgent,
	logs: readonly WorkspaceAgentLog[],
): boolean {
	return getBootstrapErrorOutputs(agent, logs).length > 0;
}

function classifyBootstrapIssue(
	agent: WorkspaceAgent,
	logs: readonly WorkspaceAgentLog[],
): AgentHealthIssue | undefined {
	const errorOutputs = getBootstrapErrorOutputs(agent, logs);
	if (errorOutputs.length === 0) {
		return undefined;
	}

	const combined = errorOutputs.join("\n");
	if (combined.includes("CODER_BOOTSTRAP_ARCH_MISMATCH")) {
		return {
			title: "Unsupported OS or architecture",
			detail:
				"The downloaded agent binary could not run on this workspace host. Check the bootstrap script logs below and verify the OS and architecture settings in your template.",
			severity: "warning",
			prominent: true,
			secondaryDocsLink: {
				label: "View supported platforms",
				path: "/install/server/requirements",
			},
		};
	}
	if (combined.includes("CODER_BOOTSTRAP_DOWNLOAD_HTTP_ERROR")) {
		return {
			title: "Failed to download agent binary",
			detail:
				"The Coder server returned an HTTP error when downloading the agent binary. Check the bootstrap script logs below, verify the configured OS and architecture, and inspect any reverse proxy in front of Coder.",
			severity: "warning",
			prominent: true,
			secondaryDocsLink: {
				label: "View supported platforms",
				path: "/install/server/requirements",
			},
		};
	}
	if (combined.includes("CODER_BOOTSTRAP_EXEC_BLOCKED")) {
		return {
			title: "Agent binary cannot be executed",
			detail:
				"The workspace blocked executing the downloaded agent binary. Check the bootstrap script logs below and set BINARY_DIR to a writable, executable directory.",
			severity: "warning",
			prominent: true,
		};
	}
	if (combined.includes("CODER_BOOTSTRAP_INVALID_BINARY")) {
		return {
			title: "Downloaded agent binary is invalid",
			detail:
				"The downloaded agent binary returned unexpected output. Verify that a reverse proxy or authentication gateway is not intercepting agent binary downloads.",
			severity: "warning",
			prominent: true,
		};
	}

	return {
		title: "Agent bootstrap script failed",
		detail:
			"The agent bootstrap script exited with an error before the agent could connect. Check the bootstrap script logs below for details.",
		severity: "warning",
		prominent: true,
	};
}

/**
 * Classifies connectivity-related health issues for an individual agent.
 * These issues affect the agent panel border color and warning visibility.
 * Script failures are excluded from this function to prevent them from
 * incorrectly suggesting agent connectivity problems.
 */
export function getAgentConnectivityIssues(
	agent: WorkspaceAgent,
	logs: readonly WorkspaceAgentLog[] = [],
): AgentHealthIssue[] {
	const issues: AgentHealthIssue[] = [];
	const bootstrapIssue = classifyBootstrapIssue(agent, logs);

	if (agent.status === "disconnected") {
		issues.push({
			title: agentConnectionMessages.disconnected.title,
			detail: agentConnectionMessages.disconnected.detail,
			severity: "warning",
			prominent: false,
		});
	}

	if (bootstrapIssue) {
		issues.push(bootstrapIssue);
	} else if (agent.status === "timeout") {
		const hasReceivedLogs = agent.logs_length > 0 || logs.length > 0;
		issues.push({
			title: agentConnectionMessages.timeout.title,
			detail: hasReceivedLogs
				? agentConnectionMessages.timeout.detail
				: "No logs have been received from the workspace agent. Verify that the workspace can resolve and reach the Coder access URL (check DNS and firewall rules), has curl or wget installed, and matches the configured OS and architecture.",
			severity: "warning",
			prominent: false,
			secondaryDocsLink: hasReceivedLogs
				? undefined
				: {
						label: "View workspace logs docs",
						path: "/admin/monitoring/logs#workspace-logs",
					},
		});
	}

	// Shutdown lifecycle states are treated as connectivity concerns rather than
	// script concerns because the workspace is actively becoming unavailable;
	// unlike startup script failures, the agent is no longer reachable once
	// shutdown begins.
	if (
		agent.lifecycle_state === "shutting_down" ||
		agent.lifecycle_state === "shutdown_error" ||
		agent.lifecycle_state === "shutdown_timeout"
	) {
		issues.push({
			title: "Workspace agent is shutting down",
			detail: "The workspace is not available while agents shut down.",
			severity: "info",
			prominent: false,
		});
	}

	if (agent.status === "connecting" && !bootstrapIssue) {
		issues.push({
			title: agentConnectionMessages.connecting.title,
			detail: agentConnectionMessages.connecting.detail,
			severity: "info",
			prominent: false,
		});
	}

	return issues;
}

/**
 * Classifies script-related health issues for an individual agent.
 * These issues are shown only in the script tabs, not in the agent panel header.
 */
export function getAgentScriptIssues(
	agent: WorkspaceAgent,
): AgentHealthIssue[] {
	const issues: AgentHealthIssue[] = [];

	// Check for script failures directly from the scripts array.
	for (const script of agent.scripts) {
		switch (script.status) {
			case "timed_out":
				issues.push({
					title: `"${script.display_name}" is taking longer than expected`,
					detail: `"${script.display_name}" has exceeded the expected time. Check the agent logs for details.`,
					severity: "warning",
					prominent: false,
				});
				break;
			case "exit_failure":
				if (script.exit_code) {
					issues.push({
						title: `"${script.display_name}" failed`,
						detail: `"${script.display_name}" exited with ${script.exit_code}. Check the agent logs for details.`,
						severity: "warning",
						prominent: false,
					});
				} else {
					issues.push({
						title: `"${script.display_name}" failed`,
						detail: `"${script.display_name}" has exited with an error. Check the agent logs for details.`,
						severity: "warning",
						prominent: false,
					});
				}
				break;
			case "pipes_left_open":
				issues.push({
					title: `"${script.display_name}" left pipes open`,
					detail: "Check the agent logs for details.",
					severity: "warning",
					prominent: false,
				});
				break;
		}
	}

	return issues;
}
