import { useEffect, useState } from "react";
import { useQueryClient } from "react-query";
import { openBuildLogStream } from "#/api/api";
import { getErrorMessage } from "#/api/errors";
import {
	workspaceBuildById,
	workspaceBuildLogs,
} from "#/api/queries/workspaceBuilds";
import type { ProvisionerJobLog } from "#/api/typesGenerated";
import { WebSocketApi } from "#/api/webSocketApi";
import { toast } from "#/components/Toaster/toast";

/** Retain streamed logs while a completed build's REST query takes over. */
export const useWorkspaceBuildLogs = (
	buildId: string | undefined,
	enabled = true,
) => {
	const queryClient = useQueryClient();
	const [logs, setLogs] = useState<ProvisionerJobLog[]>();
	const [previous, setPrevious] = useState({ buildId, enabled });
	if (buildId !== previous.buildId || enabled !== previous.enabled) {
		setPrevious({ buildId, enabled });
		if (buildId !== previous.buildId || enabled) {
			setLogs(undefined);
		}
	}

	useEffect(() => {
		if (!buildId || !enabled) {
			return;
		}
		const client = new WebSocketApi(openBuildLogStream, {
			buildLogs: {
				async isActive(id) {
					const { job } = await queryClient.fetchQuery({
						...workspaceBuildById(id),
						staleTime: 0,
						retry: false,
					});
					return !["succeeded", "failed", "canceled"].includes(job.status);
				},
				fetchFinalLogs: (id) =>
					queryClient.fetchQuery({
						...workspaceBuildLogs(id),
						staleTime: 0,
						retry: false,
					}),
			},
		});
		return client.followWorkspaceBuildLogs(buildId, {
			onLogs: (batch) =>
				setLogs((previous) => {
					const logs = [...(previous ?? []), ...batch];
					// A final REST read can fill a gap before the last streamed entry.
					const last = previous?.at(-1);
					if (last && batch[0].id < last.id) logs.sort((a, b) => a.id - b.id);
					return logs;
				}),
			onError: (error) =>
				toast.error(getErrorMessage(error, "Unable to load build logs.")),
		}).dispose;
	}, [buildId, enabled, queryClient]);

	return logs;
};
