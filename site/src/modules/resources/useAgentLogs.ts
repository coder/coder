import { useEffect, useState } from "react";
import { useQueryClient } from "react-query";
import userAgentParser from "ua-parser-js";
import { openBrowserStream } from "#/api/api";
import { getErrorMessage } from "#/api/errors";
import { agentLogs, workspaceById } from "#/api/queries/workspaces";
import type { WorkspaceAgentLog } from "#/api/typesGenerated";
import { WebSocketApi } from "#/api/webSocketApi";
import { toast } from "#/components/Toaster/toast";
import { findWorkspaceAgent } from "#/utils/workspace";

type UseAgentLogsOptions = Readonly<{
	agentId: string;
	workspaceId: string;
	enabled?: boolean;
}>;

/** Follow an agent until it leaves the latest build, keeping historical logs readable. */
export function useAgentLogs(
	options: UseAgentLogsOptions,
): readonly WorkspaceAgentLog[] {
	const { agentId, workspaceId, enabled = true } = options;
	const queryClient = useQueryClient();
	const [logs, setLogs] = useState<readonly WorkspaceAgentLog[]>([]);
	const activeId = enabled ? agentId : undefined;
	const [previousId, setPreviousId] = useState(activeId);
	if (activeId !== previousId) {
		setPreviousId(activeId);
		setLogs([]);
	}

	useEffect(() => {
		if (!enabled) {
			return;
		}
		const client = new WebSocketApi(openBrowserStream, {
			agentLogs: {
				async isActive(id) {
					const workspace = await queryClient.fetchQuery({
						...workspaceById(workspaceId),
						staleTime: 0,
						retry: false,
					});
					return Boolean(findWorkspaceAgent(workspace, id));
				},
				fetchFinalLogs: (id) =>
					queryClient.fetchQuery({
						...agentLogs(id),
						staleTime: 0,
						retry: false,
					}),
			},
		});
		return client.followWorkspaceAgentLogs(agentId, {
			// Safari 16.5 can drop large compressed agent log batches.
			noCompression:
				userAgentParser(navigator.userAgent).browser.name === "Safari",
			onLogs: (batch) =>
				setLogs((previous) =>
					[...previous, ...batch].sort(
						(a, b) => Date.parse(a.created_at) - Date.parse(b.created_at),
					),
				),
			onError: (error) =>
				toast.error(getErrorMessage(error, "Unable to load agent logs.")),
		}).dispose;
	}, [agentId, workspaceId, enabled, queryClient]);

	return logs;
}
