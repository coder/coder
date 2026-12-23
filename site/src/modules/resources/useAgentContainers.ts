import { useEffect } from "react";
import { useQuery, useQueryClient } from "react-query";
import { browserStreams } from "#/api/api";
import {
	workspaceAgentContainers,
	workspaceAgentContainersKey,
} from "#/api/queries/workspaces";
import type {
	WorkspaceAgent,
	WorkspaceAgentDevcontainer,
} from "#/api/typesGenerated";
import { createStreamNotice } from "#/utils/streamNotice";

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
		const notice = createStreamNotice(
			`Live container updates for "${agent.name}" are unavailable.`,
		);
		return browserStreams.watchAgentContainers(agent.id, {
			onError: (error) => notice.showError(error, "Unable to load containers."),
			onStateChange: notice.onStateChange,
			onMessage(data) {
				notice.clear();
				void queryClient.cancelQueries({ queryKey, exact: true });
				queryClient.setQueryData(queryKey, data);
			},
		}).dispose;
	}, [
		agent.id,
		agent.name,
		agent.status,
		isPending,
		isLoadingError,
		queryClient,
	]);

	return devcontainers;
}
