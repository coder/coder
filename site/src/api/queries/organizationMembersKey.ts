import type { PaginatedMembersRequest } from "#/api/typesGenerated";

/** Builds a filtered query key or the prefix for all organization member queries. */
export const organizationMembersKey = (
	id: string,
	req?: PaginatedMembersRequest,
) => {
	const base = ["organization", id, "members"];
	return req ? [...base, req] : base;
};
