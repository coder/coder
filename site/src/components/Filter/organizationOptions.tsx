import type { QueryClient } from "react-query";
import { permittedOrganizations } from "#/api/queries/organizations";
import type { AuthorizationCheck, Organization } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { filterOptionsByText } from "./FilterCombobox/filterQuery";
import type { FilterOption } from "./FilterCombobox/types";

/** Selects accessible organizations by lowercase name, or all if the filter is empty. */
export const listedOrganizations = (
	organizationFilter: readonly string[],
	accessibleOrganizations: readonly Organization[],
): readonly Organization[] =>
	organizationFilter.length === 0
		? accessibleOrganizations
		: accessibleOrganizations.filter((org) =>
				organizationFilter.includes(org.name.toLowerCase()),
			);

/** Filter options for organizations, labelled by display name and keyed by name. */
export const toOrganizationFilterOptions = (
	organizations: readonly Organization[],
): FilterOption[] =>
	organizations.map((organization) => ({
		label: organization.display_name || organization.name,
		value: organization.name,
		startIcon: (
			<Avatar
				key={organization.id}
				size="sm"
				fallback={organization.display_name || organization.name}
				src={organization.icon}
			/>
		),
	}));

/** Suggests organizations permitted for the requested action, filtered by name. */
export const getOrganizationFilterOptions = async (
	query: string,
	queryClient: Pick<QueryClient, "fetchQuery">,
	check: AuthorizationCheck,
): Promise<readonly FilterOption[]> => {
	const permitted = await queryClient.fetchQuery(permittedOrganizations(check));
	return filterOptionsByText(toOrganizationFilterOptions(permitted), query);
};
