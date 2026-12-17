import type { Foundation, Organization } from "#/api/typesGenerated";
import type { QueryRead } from "#/modules/foundations/queryRead";

/** A foundation with the organization it belongs to. */
export type FoundationRow = {
	organization: Organization;
	foundation: Foundation;
};

/** An organization whose foundations could not be listed. */
export type FoundationListError = {
	organization: Organization;
	error: unknown;
};

/**
 * Merges the foundations of each organization into one list sorted by
 * organization and then name, and collects the lists that failed. A list
 * whose new read failed keeps the rows of its last read.
 *
 * @param lists The read of each organization's foundations, in the order of
 * `organizations`
 */
export const mergeFoundationLists = (
	organizations: readonly Organization[],
	lists: readonly QueryRead<Foundation[]>[],
) => {
	const rows: FoundationRow[] = [];
	const errors: FoundationListError[] = [];
	let isLoading = false;

	for (const [index, organization] of organizations.entries()) {
		const list = lists[index];
		for (const foundation of list.data ?? []) {
			rows.push({ organization, foundation });
		}
		if (list.error) {
			errors.push({ organization, error: list.error });
		} else if (!list.data) {
			isLoading = true;
		}
	}

	rows.sort(
		(a, b) =>
			a.organization.name.localeCompare(b.organization.name) ||
			a.foundation.name.localeCompare(b.foundation.name),
	);
	return { rows, errors, isLoading };
};
