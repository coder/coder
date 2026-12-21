import maxBy from "lodash/maxBy";
import { useQueries } from "react-query";
import { chatModels } from "#/api/queries/chats";

/**
 * Aggregates models each organization allows the user to see. With cached data,
 * failures surface as partialError. isPending includes initial requests paused offline.
 */
export const useOrganizationChatModels = (
	organizationIds: readonly string[],
) => {
	const queries = useQueries({
		queries: organizationIds.map(chatModels),
	});

	const modelError = queries.find((query) => query.error)?.error ?? null;
	// Each organization returns the same deployment-wide provider list.
	const latest = maxBy(
		queries,
		(query) => query.data && query.dataUpdatedAt,
	)?.data;

	return {
		models: queries.flatMap((query) => query.data?.models ?? []),
		providers: latest?.providers ?? [],
		isLoading: queries.some((query) => query.isLoading),
		isFetched: queries.every((query) => query.isFetched),
		isPending: queries.some((query) => query.isPending),
		isFetching: queries.some((query) => query.isFetching),
		error: latest ? null : modelError,
		partialError: latest ? modelError : null,
	};
};
