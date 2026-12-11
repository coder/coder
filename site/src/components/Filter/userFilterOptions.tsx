import { isApiError } from "#/api/errors";
import { organizationRoles, roles } from "#/api/queries/roles";
import type { UserStatus } from "#/api/typesGenerated";
import type { FilterOption } from "#/components/Filter/FilterCombobox/types";
import { StatusIndicatorDot } from "#/components/StatusIndicator/StatusIndicator";
import type { OptionsQueryClient } from "#/utils/filters";

const doesOptionMatchQuery = (option: FilterOption, query: string): boolean => {
	const normalized = query.trim().toLowerCase();
	return (
		option.label.toLowerCase().includes(normalized) ||
		option.value.toLowerCase().includes(normalized)
	);
};

const STATUS_OPTIONS: ReadonlyArray<{
	value: UserStatus;
	label: string;
	variant: React.ComponentProps<typeof StatusIndicatorDot>["variant"];
}> = [
	{ value: "active", label: "Active", variant: "success" },
	{ value: "dormant", label: "Dormant", variant: "warning" },
	{ value: "suspended", label: "Suspended", variant: "inactive" },
];

export const getStatusFilterOptions = async (
	query: string,
): Promise<FilterOption[]> =>
	STATUS_OPTIONS.map(
		(status): FilterOption => ({
			label: status.label,
			value: status.value,
			startIcon: <StatusIndicatorDot variant={status.variant} size="md" />,
		}),
	).filter((option) => doesOptionMatchQuery(option, query));

export const getRoleFilterOptions = async (
	query: string,
	queryClient: OptionsQueryClient,
	organization?: string,
): Promise<FilterOption[]> => {
	const availableRoles = organization
		? await queryClient.fetchQuery(organizationRoles(organization))
		: await queryClient.fetchQuery(roles());
	return availableRoles
		.map(
			(role): FilterOption => ({
				label: role.display_name || role.name,
				value: role.name,
			}),
		)
		.filter((option) => doesOptionMatchQuery(option, query));
};

/**
 * Keeps organization roles available when site-role reads are forbidden.
 * Other lookup failures reject rather than silently omit a scope.
 */
export const getMemberRoleFilterOptions = async (
	query: string,
	queryClient: OptionsQueryClient,
	organization?: string,
): Promise<FilterOption[]> => {
	const siteOptions = getRoleFilterOptions(query, queryClient).then((options) =>
		options.map((option) => ({
			...option,
			group: "Site-wide",
			token: `role:${option.value}`,
		})),
	);
	if (!organization) {
		return siteOptions;
	}
	const organizationOptions = getRoleFilterOptions(
		query,
		queryClient,
		organization,
	).then((options) =>
		options.map((option) => ({
			...option,
			group: "Organization",
			token: `org_role:${option.value}`,
		})),
	);
	const [siteResult, organizationResult] = await Promise.all([
		siteOptions.catch((error: unknown) => {
			if (isApiError(error) && error.response.status === 403) {
				return [];
			}
			throw error;
		}),
		organizationOptions,
	]);
	return [...siteResult, ...organizationResult];
};

export const USER_TYPE_CHIP_KEYS: readonly string[] = ["service_account"];

export const getUserTypeFilterOptions = async (
	query: string,
): Promise<FilterOption[]> =>
	[
		{
			label: "Service account",
			value: "service_account",
			token: "service_account:true",
		},
	].filter((option) => doesOptionMatchQuery(option, query));
