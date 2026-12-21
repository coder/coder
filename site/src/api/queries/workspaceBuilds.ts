import {
	type QueryOptions,
	queryOptions,
	type UseInfiniteQueryOptions,
	type UseQueryOptions,
} from "react-query";
import { API } from "#/api/api";
import type {
	ProvisionerJobLog,
	WorkspaceBuild,
	WorkspaceBuildDebugEventRequest,
	WorkspaceBuildParameter,
	WorkspaceBuildsRequest,
} from "#/api/typesGenerated";

export function workspaceBuildParametersKey(workspaceBuildId: string) {
	return ["workspaceBuilds", workspaceBuildId, "parameters"] as const;
}

export function workspaceBuildParameters(workspaceBuildId: string) {
	return {
		queryKey: workspaceBuildParametersKey(workspaceBuildId),
		queryFn: () => API.getWorkspaceBuildParameters(workspaceBuildId),
	} as const satisfies QueryOptions<WorkspaceBuildParameter[]>;
}

export const workspaceBuildByNumber = (
	username: string,
	workspaceName: string,
	buildNumber: number,
) => {
	return {
		queryKey: ["workspaceBuild", username, workspaceName, buildNumber],
		queryFn: () =>
			API.getWorkspaceBuildByNumber(username, workspaceName, buildNumber),
	};
};

/** Scopes cached build metadata and child queries to an immutable build ID. */
export const workspaceBuildByIdKey = (workspaceBuildId: string) =>
	["workspaceBuilds", workspaceBuildId] as const;

export const workspaceBuildById = (workspaceBuildId: string) =>
	queryOptions({
		queryKey: workspaceBuildByIdKey(workspaceBuildId),
		queryFn: () => API.getWorkspaceBuild(workspaceBuildId),
	});

type ReportWorkspaceBuildDebugClickArgs = {
	workspaceBuildId: string;
	req: WorkspaceBuildDebugEventRequest;
};

export const reportWorkspaceBuildDebugClick = () => ({
	mutationFn: ({ workspaceBuildId, req }: ReportWorkspaceBuildDebugClickArgs) =>
		API.reportWorkspaceBuildDebugClick(workspaceBuildId, req),
});

export const workspaceBuildsKey = (workspaceId: string) => [
	"workspaceBuilds",
	workspaceId,
];

export const infiniteWorkspaceBuilds = (
	workspaceId: string,
	req?: WorkspaceBuildsRequest,
) => {
	const limit = req?.limit ?? 25;

	return {
		queryKey: [...workspaceBuildsKey(workspaceId), req],
		getNextPageParam: (lastPage, pages) => {
			if (lastPage.length < limit) {
				return undefined;
			}
			return pages.length + 1;
		},
		initialPageParam: 0,
		queryFn: ({ pageParam }) => {
			if (typeof pageParam !== "number") {
				throw new Error("pageParam must be a number");
			}
			return API.getWorkspaceBuilds(workspaceId, {
				limit,
				offset: pageParam <= 0 ? 0 : (pageParam - 1) * limit,
			});
		},
	} satisfies UseInfiniteQueryOptions<WorkspaceBuild[]>;
};

/** Shares the build prefix for invalidating metadata and logs together. */
export function workspaceBuildLogsKey(workspaceBuildId: string) {
	return ["workspaceBuilds", workspaceBuildId, "logs"] as const;
}

// Fetches build logs via REST. Completed build logs are immutable,
// so the query uses infinite staleTime to cache across re-mounts
// (e.g. collapsible expand/collapse cycles).
export function workspaceBuildLogs(workspaceBuildId: string) {
	return {
		queryKey: workspaceBuildLogsKey(workspaceBuildId),
		queryFn: () => API.getWorkspaceBuildLogs(workspaceBuildId),
		staleTime: Number.POSITIVE_INFINITY,
		gcTime: 10 * 60 * 1000, // 10 minutes. Avoids holding logs in cache forever.
		refetchOnMount: false,
		refetchOnReconnect: false,
		refetchOnWindowFocus: false,
	} as const satisfies UseQueryOptions<ProvisionerJobLog[]>;
}

/**
 * Timings keep arriving after the job completes: one when an agent connects
 * and one when a script finishes. This polls while an agent is starting, and
 * then until the response holds every timing that `build` reports.
 */
export const workspaceBuildTimings = (build: WorkspaceBuild) => {
	const agents = build.resources.flatMap((resource) => resource.agents ?? []);
	const isAgentStarting = agents.some(
		(agent) => agent.lifecycle_state === "starting",
	);
	const connectedAgentCount = agents.filter(
		(agent) => agent.first_connected_at,
	).length;
	const finishedScriptCount = agents
		.flatMap((agent) => agent.scripts)
		.filter((script) => script.status).length;

	return queryOptions({
		queryKey: ["workspaceBuilds", build.id, "timings"],
		queryFn: () => API.workspaceBuildTimings(build.id),
		enabled: Boolean(build.job.completed_at),
		refetchInterval: ({ state: { data } }) =>
			isAgentStarting ||
			(data?.agent_connection_timings.length ?? 0) < connectedAgentCount ||
			(data?.agent_script_timings.length ?? 0) < finishedScriptCount
				? 1_000
				: false,
	});
};
