import { useCallback, useEffect, useRef, useState } from "react";
import { useQuery } from "react-query";
import { templateVersionExternalAuth } from "#/api/queries/templates";

export type ExternalAuthPollingState = "idle" | "polling" | "abandoned";

const POLLING_TIMEOUT_MS = 60_000;

export const useExternalAuth = (
	versionId: string | undefined,
	userId: string,
) => {
	const [pollingState, setPollingState] = useState<
		Record<string, ExternalAuthPollingState>
	>({});
	const timersRef = useRef<Map<string, ReturnType<typeof setTimeout>>>(
		new Map(),
	);

	useEffect(() => {
		const timers = timersRef.current;
		return () => {
			for (const timer of timers.values()) {
				clearTimeout(timer);
			}
			timers.clear();
		};
	}, []);

	const startPollingExternalAuth = useCallback((providerId: string) => {
		const existing = timersRef.current.get(providerId);
		if (existing !== undefined) {
			clearTimeout(existing);
		}

		setPollingState((prev) => ({ ...prev, [providerId]: "polling" }));

		const timer = setTimeout(() => {
			timersRef.current.delete(providerId);
			setPollingState((prev) => {
				if (prev[providerId] !== "polling") {
					return prev;
				}
				return { ...prev, [providerId]: "abandoned" };
			});
		}, POLLING_TIMEOUT_MS);
		timersRef.current.set(providerId, timer);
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
		if (authenticatedIds.has(id)) {
			effectivePollingState[id] = "idle";
		} else {
			effectivePollingState[id] = state;
		}
	}

	const isAnyPolling = Object.values(effectivePollingState).some(
		(state) => state === "polling",
	);

	return {
		startPollingExternalAuth,
		externalAuth,
		externalAuthPollingState: effectivePollingState,
		isLoadingExternalAuth,
		externalAuthError: error,
		isPollingExternalAuth: isAnyPolling,
	};
};
