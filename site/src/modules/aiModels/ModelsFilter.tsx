import { Building2Icon, CloudCogIcon } from "lucide-react";
import { useQueryClient } from "react-query";
import type { Organization } from "#/api/typesGenerated";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import {
	extractFreeText,
	filterOptionsByText,
} from "#/components/Filter/FilterCombobox/filterQuery";
import type { FilterCategory } from "#/components/Filter/FilterCombobox/types";
import { parseFilterTokens } from "#/components/Filter/filterQuery";
import { toOrganizationFilterOptions } from "#/components/Filter/organizationOptions";
import { getProviderFilterOptions } from "./providerFilterOptions";

/** Filter key for organizations whose models the list shows. */
export const ORGANIZATION_FILTER_KEY = "organization";
/** Filter key for a provider name. */
export const PROVIDER_FILTER_KEY = "provider";
/** Search parameter for the current page of a model list. */
export const MODELS_PAGE_PARAM = "page";

/** Reads all selected organizations, providers and free text, ignoring case. */
export const parseModelFilterQuery = (query: string) => {
	const tokens = parseFilterTokens(query);
	const values = (key: string) =>
		tokens
			.filter((token) => token.key.toLowerCase() === key)
			.map((token) => token.value.toLowerCase());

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
};

/** Model filter controls. Callers apply the query to their own lists. */
export const ModelsFilter: React.FC<ModelsFilterProps> = ({
	filter,
	organizations,
}) => {
	const queryClient = useQueryClient();
	const categories: FilterCategory[] = [];

	if (organizations) {
		const options = toOrganizationFilterOptions(organizations);
		categories.push({
			key: ORGANIZATION_FILTER_KEY,
			optionsKey: `aiModels.organization.${options.map((option) => option.value).join(",")}`,
			label: "Organization",
			icon: <Building2Icon />,
			multiSelect: true,
			getOptions: async (query: string) => filterOptionsByText(options, query),
		});
	}

	categories.push({
		key: PROVIDER_FILTER_KEY,
		optionsKey: "aiModels.provider",
		label: "Provider",
		icon: <CloudCogIcon />,
		singleSelect: true,
		getOptions: (query: string) => getProviderFilterOptions(query, queryClient),
	});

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
