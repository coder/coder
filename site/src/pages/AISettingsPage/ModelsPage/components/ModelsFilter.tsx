import { ArchiveIcon, Building2Icon, CloudCogIcon } from "lucide-react";
import { useQueryClient } from "react-query";
import type { Organization } from "#/api/typesGenerated";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import { filterOptionsByText } from "#/components/Filter/FilterCombobox/filterQuery";
import type {
	FilterCategory,
	FilterOption,
} from "#/components/Filter/FilterCombobox/types";
import { toOrganizationFilterOptions } from "#/components/Filter/organizationOptions";
import { getProviderFilterOptions } from "#/modules/aiModels/providerFilterOptions";

/** Filter key for the organizations whose models the page lists. */
export const ORGANIZATION_FILTER_KEY = "organization";
/** Filter key for the provider name the models list is narrowed to. */
export const PROVIDER_FILTER_KEY = "provider";
/** Filter key for the lifecycle state the models list shows. */
export const STATE_FILTER_KEY = "state";
/** The lifecycle states an admin can list. */
const STATE_FILTER_OPTIONS: readonly FilterOption[] = [
	{ label: "Active", value: "active" },
	{ label: "Retired", value: "retired" },
];

type ModelsFilterProps = {
	filter: UseFilterResult;
	/** Organizations to offer. The category is hidden when undefined. */
	organizations: readonly Organization[] | undefined;
	/** Offers the State category, which only admins can use. */
	isAdminView: boolean;
};

/**
 * Filters the models list by any number of organizations, one provider, state
 * (when in admin view), and free text.
 */
export const ModelsFilter: React.FC<ModelsFilterProps> = ({
	filter,
	organizations,
	isAdminView,
}) => {
	const queryClient = useQueryClient();
	const categories: FilterCategory[] = [];
	if (organizations) {
		const organizationOptions = toOrganizationFilterOptions(organizations);
		categories.push({
			key: ORGANIZATION_FILTER_KEY,
			optionsKey: `aiModels.organization.${organizationOptions.map((option) => option.value).join(",")}`,
			label: "Organization",
			icon: <Building2Icon />,
			multiSelect: true,
			getOptions: async (query) =>
				filterOptionsByText(organizationOptions, query),
		});
	}
	categories.push({
		key: PROVIDER_FILTER_KEY,
		optionsKey: "aiModels.provider",
		label: "Provider",
		icon: <CloudCogIcon />,
		singleSelect: true,
		getOptions: (query) => getProviderFilterOptions(query, queryClient),
	});
	if (isAdminView) {
		categories.push({
			key: STATE_FILTER_KEY,
			optionsKey: "aiModels.state",
			label: "State",
			icon: <ArchiveIcon />,
			singleSelect: true,
			getOptions: async (query) =>
				filterOptionsByText(STATE_FILTER_OPTIONS, query),
		});
	}

	return (
		<div className="mb-4 flex min-w-0 flex-col">
			<FilterCombobox
				value={filter.query}
				onChange={filter.update}
				categories={categories}
				placeholder="Search and filter models…"
				className="w-full min-w-0 self-start sm:w-auto sm:min-w-lg sm:max-w-full"
			/>
		</div>
	);
};
