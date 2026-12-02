import { useCallback, useEffect, useState } from "react";
import { useQuery } from "react-query";
import { templateVersionExternalAuth } from "#/api/queries/templates";

export type ExternalAuthPollingState = "idle" | "polling" | "abandoned";

export const useExternalAuth = (
	versionId: string | undefined,
	userId: string,
) => {
	const [pollingState, setPollingState] = useState<
		Record<string, ExternalAuthPollingState>
	>({});

	const startPollingExternalAuth = useCallback((providerId: string) => {
		setPollingState((prev) => ({ ...prev, [providerId]: "polling" }));
	}, []);

	const {
		data: externalAuth,
		isPending: isLoadingExternalAuth,
		error,
	} = useQuery({
		...templateVersionExternalAuth(versionId ?? "", userId),
		enabled: Boolean(versionId),
		refetchInterval: (query) => {
			const authenticatedIds = new Set(
				query.state.data
					?.filter((auth) => auth.authenticated)
					.map((auth) => auth.id),
			);
			const hasUnauthenticatedPoller = Object.entries(pollingState).some(
				([id, state]) => state === "polling" && !authenticatedIds.has(id),
			);
			if (hasUnauthenticatedPoller) {
				return 1000;
			}
			return false;
		},
	});

	const authenticatedIds = new Set(
		externalAuth?.filter((auth) => auth.authenticated).map((auth) => auth.id),
	);
	const effectivePollingState: Record<string, ExternalAuthPollingState> = {};
	for (const [id, state] of Object.entries(pollingState)) {
		if (authenticatedIds.has(id) && state === "polling") {
			effectivePollingState[id] = "idle";
		} else {
			effectivePollingState[id] = state;
		}
	}

	const pollingIdsKey = Object.entries(effectivePollingState)
		.filter(([, state]) => state === "polling")
		.map(([id]) => id)
		.join(",");
	const isAnyPolling = pollingIdsKey.length > 0;

	// Per-provider 60-second timeout.
	useEffect(() => {
		if (!pollingIdsKey) {
			return;
		}
		const pollingIds = pollingIdsKey.split(",");

		const timers = pollingIds.map((id) =>
			setTimeout(() => {
				setPollingState((prev) =>
					prev[id] === "polling" ? { ...prev, [id]: "abandoned" } : prev,
				);
			}, 60_000),
		);

		return () => {
			for (const t of timers) {
				clearTimeout(t);
			}
		};
	}, [pollingIdsKey]);

	return {
		startPollingExternalAuth,
		externalAuth,
		externalAuthPollingState: effectivePollingState,
		isLoadingExternalAuth,
		externalAuthError: error,
		isPollingExternalAuth: isAnyPolling,
	};
};
