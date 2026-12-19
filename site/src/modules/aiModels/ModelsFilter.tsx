import { Building2Icon, CloudCogIcon } from "lucide-react";
import { useQueryClient } from "react-query";
import type { Organization } from "#/api/typesGenerated";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import {
	extractFreeText,
	filterOptionsByText,
} from "#/components/Filter/FilterCombobox/filterQuery";
import type {
	FilterCategory,
	FilterOption,
} from "#/components/Filter/FilterCombobox/types";
import { parseFilterTokens } from "#/components/Filter/filterQuery";
import { toOrganizationFilterOptions } from "#/components/Filter/organizationOptions";
import { getProviderFilterOptions } from "./providerFilterOptions";

/** Filter key for the organizations whose models the page lists. */
export const ORGANIZATION_FILTER_KEY = "organization";
/** Filter key for a provider name or catalog ID. */
export const PROVIDER_FILTER_KEY = "provider";

/** Reads all selected organizations, providers and free text, ignoring case. */
export const parseModelFilters = (query: string) => {
	const tokens = parseFilterTokens(query.toLowerCase());
	const values = (key: string) =>
		tokens.filter((token) => token.key === key).map((token) => token.value);
	return {
		organizations: values(ORGANIZATION_FILTER_KEY),
		providers: values(PROVIDER_FILTER_KEY),
		search: extractFreeText(query, [
			ORGANIZATION_FILTER_KEY,
			PROVIDER_FILTER_KEY,
		]).toLowerCase(),
	};
};

type ModelsFilterProps = {
	filter: UseFilterResult;
	/** Organizations to offer. The category is hidden when undefined. */
	organizations: readonly Organization[] | undefined;
	/** Supplied options allow multi-select instead of the single-provider lookup. */
	providerOptions?: readonly FilterOption[];
	className?: string;
};

/** Model filter controls. Callers apply the query to their own lists. */
export const ModelsFilter: React.FC<ModelsFilterProps> = ({
	filter,
	organizations,
	providerOptions,
	className = "w-full min-w-0 self-start sm:w-auto sm:min-w-lg sm:max-w-full",
}) => {
	const queryClient = useQueryClient();
	const categories: FilterCategory[] = [];
	if (organizations) {
		const organizationOptions = toOrganizationFilterOptions(organizations);
		categories.push({
			key: ORGANIZATION_FILTER_KEY,
			optionsKey: `aiModels.organization.${organizationOptions.map(({ value, label }) => `${value}:${label}`).join(",")}`,
			label: "Organization",
			icon: <Building2Icon />,
			multiSelect: true,
			getOptions: async (query) =>
				filterOptionsByText(organizationOptions, query),
		});
	}
	categories.push({
		key: PROVIDER_FILTER_KEY,
		label: "Provider",
		icon: <CloudCogIcon />,
		...(providerOptions
			? {
					optionsKey: `aiModels.providers.${providerOptions.map(({ value, label }) => `${value}:${label}`).join(",")}`,
					multiSelect: true,
					chipLabelOnly: true,
					getOptions: async (query) =>
						filterOptionsByText(providerOptions, query),
				}
			: {
					optionsKey: "aiModels.provider",
					singleSelect: true,
					getOptions: (query) => getProviderFilterOptions(query, queryClient),
				}),
	});

	return (
		<div className="mb-4 flex min-w-0 flex-col">
			<FilterCombobox
				value={filter.query}
				onChange={filter.update}
				categories={categories}
				placeholder="Search and filter models…"
				className={className}
			/>
		</div>
	);
};
