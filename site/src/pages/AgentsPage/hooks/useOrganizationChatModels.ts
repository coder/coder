import maxBy from "lodash/maxBy";
import { useQueries } from "react-query";
import { chatModels } from "#/api/queries/chats";

/**
 * Aggregates chat models across the given organizations.
 *
 * Each model endpoint applies its model ACL. Any request failure is reported
 * through partialError while cached data is present, so callers keep showing
 * cached models during a failed background refetch.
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
		isFetching: queries.some((query) => query.isFetching),
		error: latest ? null : modelError,
		partialError: latest ? modelError : null,
	};
};
