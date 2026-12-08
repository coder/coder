import dayjs from "dayjs";
import type {
	Workspace,
	WorkspaceAgent,
	WorkspaceAgentLifecycle,
	WorkspaceBuild,
} from "#/api/typesGenerated";
import {
	MockCanceledWorkspace,
	MockCancelingWorkspace,
	MockDeletedWorkspace,
	MockDeletingWorkspace,
	MockFailedWorkspace,
	MockStartingWorkspace,
	MockStoppedWorkspace,
	MockStoppingWorkspace,
	MockWorkspace,
	MockWorkspaceAgent,
} from "#/testHelpers/entities";
import {
	getOverviewWorkspaceStatus,
	type OverviewWorkspaceStatus,
} from "./overviewWorkspaceStatus";

const now = dayjs("2025-01-01T12:00:00Z");

const inMinutes = (minutes: number) => now.add(minutes, "minute").toISOString();

const running = ({
	healthy = true,
	...build
}: Pick<WorkspaceBuild, "deadline" | "max_deadline"> & {
	healthy?: boolean;
} = {}): Workspace => ({
	...MockWorkspace,
	health: { healthy, failing_agents: [] },
	latest_build: {
		...MockWorkspace.latest_build,
		status: "running",
		deadline: undefined,
		max_deadline: undefined,
		...build,
	},
});

const agentIn = (lifecycle_state: WorkspaceAgentLifecycle): WorkspaceAgent => ({
	...MockWorkspaceAgent,
	lifecycle_state,
});

const readyAgent = agentIn("ready");

describe("getOverviewWorkspaceStatus", () => {
	it.each<{
		name: string;
		workspace: Workspace;
		agent?: WorkspaceAgent;
		expected: OverviewWorkspaceStatus;
	}>([
		{
			name: "a failed build",
			workspace: MockFailedWorkspace,
			expected: { kind: "issue", label: "Failed" },
		},
		{
			name: "a failed startup script",
			workspace: running(),
			agent: agentIn("start_error"),
			expected: { kind: "issue", label: "Startup failed" },
		},
		{
			name: "a startup script that timed out",
			workspace: running(),
			agent: agentIn("start_timeout"),
			expected: { kind: "issue", label: "Startup failed" },
		},
		{
			name: "an unhealthy workspace",
			workspace: running({ healthy: false }),
			agent: readyAgent,
			expected: { kind: "issue", label: "Unhealthy" },
		},
		{
			name: "an unhealthy workspace that also stops soon",
			workspace: running({ deadline: inMinutes(30), healthy: false }),
			agent: readyAgent,
			expected: { kind: "issue", label: "Unhealthy" },
		},
		{
			name: "a stop under an hour away",
			workspace: running({ deadline: inMinutes(58) }),
			agent: readyAgent,
			expected: { kind: "stopping_soon", label: "Stops in 58m" },
		},
		{
			name: "a required stop within two hours",
			workspace: running({
				deadline: inMinutes(112),
				max_deadline: inMinutes(112),
			}),
			agent: readyAgent,
			expected: { kind: "stopping_soon", label: "Stops in 1h 52m" },
		},
		{
			name: "a stop that can still be extended",
			workspace: running({
				deadline: inMinutes(112),
				max_deadline: inMinutes(300),
			}),
			agent: readyAgent,
			expected: { kind: "running", label: "Running" },
		},
		{
			name: "the last seconds before the stop",
			workspace: running({ deadline: now.add(20, "second").toISOString() }),
			agent: readyAgent,
			expected: { kind: "stopping_soon", label: "Stops in 1m" },
		},
		{
			name: "a deadline that has passed",
			workspace: running({ deadline: inMinutes(-1) }),
			agent: readyAgent,
			expected: { kind: "in_progress", label: "Stopping" },
		},
		{
			name: "an agent whose startup script still runs",
			workspace: running({ healthy: false }),
			agent: agentIn("starting"),
			expected: { kind: "in_progress", label: "Preparing" },
		},
		{
			name: "a starting build",
			workspace: MockStartingWorkspace,
			expected: { kind: "in_progress", label: "Starting" },
		},
		{
			name: "a stopping build",
			workspace: MockStoppingWorkspace,
			expected: { kind: "in_progress", label: "Stopping" },
		},
		{
			name: "a canceling build",
			workspace: MockCancelingWorkspace,
			expected: { kind: "in_progress", label: "Canceling" },
		},
		{
			name: "a deleting build",
			workspace: MockDeletingWorkspace,
			expected: { kind: "in_progress", label: "Deleting" },
		},
		{
			name: "a running workspace without a stop time",
			workspace: running(),
			agent: readyAgent,
			expected: { kind: "running", label: "Running" },
		},
		{
			name: "a stopped workspace",
			workspace: MockStoppedWorkspace,
			expected: { kind: "stopped", label: "Stopped" },
		},
		{
			name: "a canceled build",
			workspace: MockCanceledWorkspace,
			expected: { kind: "stopped", label: "Canceled" },
		},
		{
			name: "a deleted workspace",
			workspace: MockDeletedWorkspace,
			expected: { kind: "stopped", label: "Deleted" },
		},
	])("reports $expected.label for $name", ({ workspace, agent, expected }) => {
		expect(getOverviewWorkspaceStatus(workspace, agent, now)).toEqual(expected);
	});
});
