import type { Workspace, WorkspaceAgent } from "#/api/typesGenerated";
import { MockWorkspace, MockWorkspaceAgent } from "#/testHelpers/entities";
import {
	getOverviewWorkspaceStatus,
	type OverviewWorkspaceStatus,
} from "./overviewWorkspace";

const now = Date.parse("2026-01-01T12:00:00Z");
const inMinutes = (minutes: number) =>
	new Date(now + minutes * 60_000).toISOString();

type StatusCase = {
	name: string;
	/** Overrides a running build that stops in eight hours. */
	build?: Partial<Workspace["latest_build"]>;
	unhealthy?: boolean;
	lifecycle?: WorkspaceAgent["lifecycle_state"];
	expected: OverviewWorkspaceStatus;
};

describe("getOverviewWorkspaceStatus", () => {
	it.each<StatusCase>([
		{
			name: "a failed build",
			build: { status: "failed" },
			expected: { kind: "issue", label: "Failed" },
		},
		{
			name: "a failed startup script, even with the stop near",
			build: { deadline: inMinutes(10) },
			lifecycle: "start_error",
			expected: { kind: "issue", label: "Startup failed" },
		},
		{
			name: "an unhealthy workspace",
			unhealthy: true,
			expected: { kind: "issue", label: "Unhealthy" },
		},
		{
			name: "a stop under an hour away, even while the agent starts",
			build: { deadline: inMinutes(58) },
			lifecycle: "starting",
			expected: { kind: "stopping_soon", label: "Stops in 58m" },
		},
		{
			name: "the last seconds before a stop",
			build: { deadline: inMinutes(0.5) },
			expected: { kind: "stopping_soon", label: "Stops in 1m" },
		},
		{
			name: "a stop that is already due",
			build: { deadline: inMinutes(-2) },
			expected: { kind: "in_progress", label: "Stopping" },
		},
		{
			name: "a required stop under two hours away",
			build: { deadline: inMinutes(112), max_deadline: inMinutes(112) },
			expected: { kind: "stopping_soon", label: "Stops in 1h 52m" },
		},
		{
			name: "a stop over an hour away that can still be extended",
			build: { deadline: inMinutes(112), max_deadline: inMinutes(600) },
			expected: { kind: "running", label: "Running" },
		},
		{
			name: "a stop an hour away",
			build: { deadline: inMinutes(60) },
			expected: { kind: "running", label: "Running" },
		},
		{
			name: "a workspace without autostop",
			build: { deadline: undefined },
			expected: { kind: "running", label: "Running" },
		},
		{
			name: "an agent that has not connected yet, which the API calls unhealthy",
			unhealthy: true,
			lifecycle: "created",
			expected: { kind: "in_progress", label: "Preparing" },
		},
		{
			name: "a build that is starting, whatever its deadline",
			build: { status: "starting", deadline: inMinutes(5) },
			expected: { kind: "in_progress", label: "Starting" },
		},
		{
			name: "a stopped workspace",
			build: { status: "stopped" },
			expected: { kind: "stopped", label: "Stopped" },
		},
	])(
		"reports $expected.label for $name",
		({ build, unhealthy = false, lifecycle = "ready", expected }) => {
			const workspace: Workspace = {
				...MockWorkspace,
				health: { healthy: !unhealthy, failing_agents: [] },
				latest_build: {
					...MockWorkspace.latest_build,
					status: "running",
					deadline: inMinutes(480),
					...build,
				},
			};
			const agent: WorkspaceAgent = {
				...MockWorkspaceAgent,
				lifecycle_state: lifecycle,
			};

			expect(getOverviewWorkspaceStatus(workspace, agent, now)).toEqual(
				expected,
			);
		},
	);
});
