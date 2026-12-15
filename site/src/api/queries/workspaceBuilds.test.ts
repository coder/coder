import { QueryObserver } from "react-query";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	onTestFinished,
	vi,
} from "vitest";
import { API } from "#/api/api";
import type {
	WorkspaceAgent,
	WorkspaceAgentScript,
	WorkspaceBuild,
	WorkspaceBuildTimings,
} from "#/api/typesGenerated";
import { WorkspaceTimingsResponse } from "#/modules/workspaces/WorkspaceTiming/storybookData";
import {
	MockRunningProvisionerJob,
	MockWorkspaceAgentConnecting,
	MockWorkspaceAgentReady,
	MockWorkspaceAgentScript,
	MockWorkspaceAgentStarting,
	MockWorkspaceBuild,
	MockWorkspaceResource,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { workspaceBuildTimings } from "./workspaceBuilds";

const mockFinishedScript: WorkspaceAgentScript = {
	...MockWorkspaceAgentScript,
	status: "ok",
};

const mockFinishedDevcontainerScript: WorkspaceAgentScript = {
	...mockFinishedScript,
	id: "devcontainer-script",
	display_name: "Dev Container (app)",
	run_on_start: false,
};

const mockCronScript: WorkspaceAgentScript = {
	...MockWorkspaceAgentScript,
	id: "cron-script",
	cron: "0 * * * *",
	run_on_start: false,
};

const mockReadyAgent: WorkspaceAgent = {
	...MockWorkspaceAgentReady,
	first_connected_at: "2024-10-14T11:30:56Z",
	scripts: [mockCronScript],
};

const mockBuildJobRunning: WorkspaceBuild = {
	...MockWorkspaceBuild,
	status: "starting",
	job: { ...MockRunningProvisionerJob, completed_at: undefined },
	resources: [],
};

const mockBuildAgentConnecting: WorkspaceBuild = {
	...MockWorkspaceBuild,
	resources: [
		{ ...MockWorkspaceResource, agents: [MockWorkspaceAgentConnecting] },
	],
};

const mockBuildAgentStarting: WorkspaceBuild = {
	...MockWorkspaceBuild,
	resources: [
		{ ...MockWorkspaceResource, agents: [MockWorkspaceAgentStarting] },
	],
};

const mockBuildAgentReady: WorkspaceBuild = {
	...MockWorkspaceBuild,
	resources: [{ ...MockWorkspaceResource, agents: [mockReadyAgent] }],
};

const mockBuildCronScriptRan: WorkspaceBuild = {
	...MockWorkspaceBuild,
	resources: [
		{
			...MockWorkspaceResource,
			agents: [
				{
					...mockReadyAgent,
					scripts: [{ ...mockCronScript, status: "ok" }],
				},
			],
		},
	],
};

const mockBuildDevcontainerCreated: WorkspaceBuild = {
	...MockWorkspaceBuild,
	resources: [
		{
			...MockWorkspaceResource,
			agents: [
				{
					...mockReadyAgent,
					scripts: [mockFinishedScript, mockFinishedDevcontainerScript],
				},
			],
		},
	],
};

const mockNoAgentTimings: WorkspaceBuildTimings = {
	...WorkspaceTimingsResponse,
	agent_connection_timings: [],
	agent_script_timings: [],
};

const mockConnectionTimings: WorkspaceBuildTimings = {
	...WorkspaceTimingsResponse,
	agent_script_timings: [],
};

const mockOneScriptTimings: WorkspaceBuildTimings = {
	...WorkspaceTimingsResponse,
	agent_script_timings: WorkspaceTimingsResponse.agent_script_timings.slice(
		0,
		1,
	),
};

const mockTwoScriptTimings: WorkspaceBuildTimings = {
	...WorkspaceTimingsResponse,
	agent_script_timings: WorkspaceTimingsResponse.agent_script_timings.slice(
		0,
		2,
	),
};

describe("workspaceBuildTimings", () => {
	beforeEach(() => {
		vi.useFakeTimers();
	});
	afterEach(() => {
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	it.each<{
		name: string;
		build: WorkspaceBuild;
		staleTimings?: WorkspaceBuildTimings;
		timings: WorkspaceBuildTimings;
		requests: number;
	}>([
		{
			name: "does not fetch before the job completes",
			build: mockBuildJobRunning,
			timings: mockNoAgentTimings,
			requests: 0,
		},
		{
			name: "does not wait for a start script that has not run",
			build: mockBuildAgentConnecting,
			timings: mockNoAgentTimings,
			requests: 1,
		},
		{
			name: "settles when a script that does not run on start has a timing too",
			build: mockBuildDevcontainerCreated,
			timings: mockTwoScriptTimings,
			requests: 1,
		},
		{
			name: "refetches until it holds the agent connection that the build reports",
			build: mockBuildAgentReady,
			staleTimings: mockNoAgentTimings,
			timings: mockConnectionTimings,
			requests: 2,
		},
		{
			name: "refetches every second while an agent is starting",
			build: mockBuildAgentStarting,
			timings: mockConnectionTimings,
			requests: 11,
		},
	])("$name", async ({ build, staleTimings, timings, requests }) => {
		const fetchTimings = vi
			.spyOn(API, "workspaceBuildTimings")
			.mockResolvedValue(timings);
		if (staleTimings) {
			fetchTimings.mockResolvedValueOnce(staleTimings);
		}
		onTestFinished(
			new QueryObserver(
				createTestQueryClient(),
				workspaceBuildTimings(build),
			).subscribe(() => {}),
		);

		await vi.advanceTimersByTimeAsync(10_000);

		expect(fetchTimings).toHaveBeenCalledTimes(requests);
	});

	it("refetches when a later build reports that a script has finished", async () => {
		const fetchTimings = vi
			.spyOn(API, "workspaceBuildTimings")
			.mockResolvedValueOnce(mockConnectionTimings)
			.mockResolvedValue(mockOneScriptTimings);
		const observer = new QueryObserver(
			createTestQueryClient(),
			workspaceBuildTimings(mockBuildAgentReady),
		);
		onTestFinished(observer.subscribe(() => {}));
		await vi.advanceTimersByTimeAsync(10_000);
		expect(fetchTimings).toHaveBeenCalledTimes(1);

		observer.setOptions(workspaceBuildTimings(mockBuildCronScriptRan));
		await vi.advanceTimersByTimeAsync(10_000);

		expect(fetchTimings).toHaveBeenCalledTimes(2);
	});
});
