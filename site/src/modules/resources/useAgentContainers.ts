import { useEffect } from "react";
import { useQuery, useQueryClient } from "react-query";
import { browserStreams } from "#/api/api";
import { getErrorMessage } from "#/api/errors";
import {
	workspaceAgentContainers,
	workspaceAgentContainersKey,
} from "#/api/queries/workspaces";
import type {
	WorkspaceAgent,
	WorkspaceAgentDevcontainer,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";

export function useAgentContainers(
	agent: WorkspaceAgent,
): readonly WorkspaceAgentDevcontainer[] | undefined {
	const queryClient = useQueryClient();

	const {
		data: devcontainers,
		isLoadingError,
		isPending,
	} = useQuery({
		...workspaceAgentContainers(agent),
		select: (res) => res.devcontainers,
	});

	useEffect(() => {
		if (agent.status !== "connected" || isPending || isLoadingError) {
			return;
		}

		const queryKey = workspaceAgentContainersKey(agent.id);
		return browserStreams.watchAgentContainers(agent.id, {
			onError: (error) =>
				toast.error(getErrorMessage(error, "Unable to load containers.")),
			onMessage(data) {
				void queryClient.cancelQueries({ queryKey, exact: true });
				queryClient.setQueryData(queryKey, data);
			},
		}).dispose;
	}, [agent.id, agent.status, isPending, isLoadingError, queryClient]);

	return devcontainers;
}
