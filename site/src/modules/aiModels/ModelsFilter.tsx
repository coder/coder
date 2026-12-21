import { Building2Icon, CloudCogIcon } from "lucide-react";
import { useQueryClient } from "react-query";
import { useSearchParams } from "react-router";
import type { Organization } from "#/api/typesGenerated";
import { type UseFilterResult, useFilter } from "#/components/Filter/Filter";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import {
	extractFreeText,
	filterOptionsByText,
} from "#/components/Filter/FilterCombobox/filterQuery";
import type {
	FilterCategory,
	FilterOption,
} from "#/components/Filter/FilterCombobox/types";
import {
	parseFilterTokens,
	stringifyFilter,
} from "#/components/Filter/filterQuery";
import { toOrganizationFilterOptions } from "#/components/Filter/organizationOptions";
import { getProviderFilterOptions } from "./providerFilterOptions";

const ORGANIZATION_FILTER_KEY = "organization";
/** Filter key for a provider name or catalog ID. */
export const PROVIDER_FILTER_KEY = "provider";

/** Search parameter for the current page of a model list. */
export const MODELS_PAGE_PARAM = "page";

/** Changing the filter resets pagination on the current page. */
export const useModelsFilter = (defaultOrganization: string | undefined) => {
	const [searchParams, setSearchParams] = useSearchParams();

	const filter = useFilter({
		searchParams,
		fallbackFilter: stringifyFilter({
			[ORGANIZATION_FILTER_KEY]: defaultOrganization,
		}),
		onSearchParamsChange: (next) => {
			next.delete(MODELS_PAGE_PARAM);
			setSearchParams(next, { replace: true });
		},
	});
	// Pagination needs the same params when a filter update hasn't reached the URL yet.
	return { ...filter, searchParams };
};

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

const multiSelectOptions = (key: string, options: readonly FilterOption[]) => {
	const labels = options.map(({ value, label }) => [value, label]);

	return {
		key,
		optionsKey: `aiModels.${key}.${JSON.stringify(labels)}`,
		multiSelect: true,
		chipLabelOnly: key === PROVIDER_FILTER_KEY,
		getOptions: async (query: string) => filterOptionsByText(options, query),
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
		categories.push({
			label: "Organization",
			icon: <Building2Icon />,
			...multiSelectOptions(
				ORGANIZATION_FILTER_KEY,
				toOrganizationFilterOptions(organizations),
			),
		});
	}

	const providerSource = providerOptions
		? multiSelectOptions(PROVIDER_FILTER_KEY, providerOptions)
		: {
				key: PROVIDER_FILTER_KEY,
				optionsKey: "aiModels.provider",
				singleSelect: true,
				getOptions: (query: string) =>
					getProviderFilterOptions(query, queryClient),
			};

	categories.push({
		label: "Provider",
		icon: <CloudCogIcon />,
		...providerSource,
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
