import { useState } from "react";
import { useQuery } from "react-query";
import { templateVersionExternalAuth } from "#/api/queries/templates";
import type { TemplateVersionExternalAuth } from "#/api/typesGenerated";

export type ExternalAuthPollingState = "idle" | "polling" | "abandoned";

const POLLING_TIMEOUT_MS = 60_000;
const POLLING_INTERVAL_MS = 1_000;

const getPollingStates = (
	pollingStartedAt: Record<string, number>,
	externalAuth: readonly TemplateVersionExternalAuth[] | undefined,
	now: number,
): Record<string, ExternalAuthPollingState> => {
	const authenticatedIds = new Set(
		externalAuth?.filter((auth) => auth.authenticated).map((auth) => auth.id),
	);

	const states: Record<string, ExternalAuthPollingState> = {};
	for (const [id, startedAt] of Object.entries(pollingStartedAt)) {
		if (authenticatedIds.has(id)) {
			states[id] = "idle";
		} else if (now - startedAt >= POLLING_TIMEOUT_MS) {
			states[id] = "abandoned";
		} else {
			states[id] = "polling";
		}
	}
	return states;
};

export const useExternalAuth = (
	versionId: string | undefined,
	userId: string,
) => {
	const [pollingStartedAt, setPollingStartedAt] = useState<
		Record<string, number>
	>({});

	const startPollingExternalAuth = (providerId: string) => {
		setPollingStartedAt((prev) => ({ ...prev, [providerId]: Date.now() }));
	};

	const {
		data: externalAuth,
		isPending: isLoadingExternalAuth,
		error,
		dataUpdatedAt,
		errorUpdatedAt,
	} = useQuery({
		...templateVersionExternalAuth(versionId ?? "", userId),
		enabled: Boolean(versionId),
		refetchInterval: (query) => {
			const now = Math.max(
				query.state.dataUpdatedAt,
				query.state.errorUpdatedAt,
			);
			const states = getPollingStates(pollingStartedAt, query.state.data, now);
			if (Object.values(states).includes("polling")) {
				return POLLING_INTERVAL_MS;
			}
			return false;
		},
	});

	const externalAuthPollingState = getPollingStates(
		pollingStartedAt,
		externalAuth,
		Math.max(dataUpdatedAt, errorUpdatedAt),
	);
	const isPollingExternalAuth = Object.values(
		externalAuthPollingState,
	).includes("polling");

	return {
		startPollingExternalAuth,
		externalAuth,
		externalAuthPollingState,
		isLoadingExternalAuth,
		externalAuthError: error,
		isPollingExternalAuth,
	};
};
