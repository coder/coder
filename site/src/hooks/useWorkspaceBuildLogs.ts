import { useEffect, useState } from "react";
import { useQueryClient } from "react-query";
import { API, browserStreams } from "#/api/api";
import { getErrorMessage } from "#/api/errors";
import { workspaceBuildById } from "#/api/queries/workspaceBuilds";
import type { ProvisionerJobLog } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";

/** Stream a build's logs while enabled. Disabling keeps them until the build changes. */
export const useWorkspaceBuildLogs = (
	buildId: string | undefined,
	enabled = true,
) => {
	const queryClient = useQueryClient();
	const [logs, setLogs] = useState<ProvisionerJobLog[]>();
	const [streamArgs, setStreamArgs] = useState({ buildId, enabled });
	if (buildId !== streamArgs.buildId || enabled !== streamArgs.enabled) {
		setStreamArgs({ buildId, enabled });
		// Each stream starts at the first log.
		if (buildId !== streamArgs.buildId || enabled) setLogs(undefined);
	}

	useEffect(() => {
		if (!buildId || !enabled) {
			return;
		}
		return browserStreams.followBuildLogs(buildId, {
			async isActive(id) {
				const { job } = await queryClient.fetchQuery({
					...workspaceBuildById(id),
					staleTime: 0,
					retry: false,
				});
				return !["succeeded", "failed", "canceled"].includes(job.status);
			},
			fetchFinalLogs: (id, after) => API.getWorkspaceBuildLogs(id, after),
			onLogs: (batch) =>
				setLogs((previousLogs) => {
					const logs = [...(previousLogs ?? []), ...batch];
					// A final REST read can fill a gap before the last streamed entry.
					const last = previousLogs?.at(-1);
					if (last && batch[0].id < last.id) logs.sort((a, b) => a.id - b.id);
					return logs;
				}),
			onError: (error) =>
				toast.error(getErrorMessage(error, "Unable to load build logs.")),
		}).dispose;
	}, [buildId, enabled, queryClient]);

	return logs;
};
