import { CircleDotIcon, IdCardIcon, TagIcon } from "lucide-react";
import { useMemo } from "react";
import { useQueryClient } from "react-query";
import {
	getValidationErrorMessage,
	hasError,
	isApiValidationError,
} from "#/api/errors";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import type { FilterCategory } from "#/components/Filter/FilterCombobox/types";
import {
	getMemberRoleFilterOptions,
	getStatusFilterOptions,
	getUserTypeFilterOptions,
	USER_TYPE_CHIP_KEYS,
} from "#/components/Filter/userFilterOptions";

type MembersFilterProps = {
	filter: UseFilterResult;
	error?: unknown;
	organizationName?: string;
};

/** Filters members, with organization roles available when an organization name is supplied. */
export const MembersFilter: React.FC<MembersFilterProps> = ({
	filter,
	error,
	organizationName,
}) => {
	const queryClient = useQueryClient();
	// Stable categories preserve the combobox's memoized chip keys.
	const categories = useMemo(
		(): FilterCategory[] => [
			{
				key: "status",
				optionsKey: "members.status",
				label: "Status",
				icon: <CircleDotIcon />,
				inlineOptions: true,
				inlineOptionsIcons: true,
				getOptions: getStatusFilterOptions,
			},
			{
				key: "attribute",
				optionsKey: "members.attribute",
				label: "User type",
				icon: <TagIcon />,
				chipKeys: USER_TYPE_CHIP_KEYS,
				inlineOptions: true,
				inlineOptionsLabel: "User type is…",
				chipLabelOnly: true,
				getOptions: getUserTypeFilterOptions,
			},
			{
				key: "role",
				optionsKey: organizationName
					? `members.role.${organizationName}`
					: "members.role",
				label: "Roles",
				icon: <IdCardIcon />,
				chipKeys: organizationName ? ["role", "org_role"] : undefined,
				singleSelect: true,
				alwaysSearchable: true,
				getOptions: (query) =>
					getMemberRoleFilterOptions(query, queryClient, organizationName),
			},
		],
		[organizationName, queryClient],
	);

	return (
		<FilterCombobox
			value={filter.query}
			onChange={filter.update}
			categories={categories}
			placeholder="Search and filter members…"
			className="w-full min-w-0 self-start sm:w-auto sm:min-w-lg sm:max-w-full"
			errorMessage={
				hasError(error) && isApiValidationError(error)
					? getValidationErrorMessage(error)
					: undefined
			}
		/>
	);
};
