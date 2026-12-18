import { aiProvidersIncludingDeleted } from "#/api/queries/aiProviders";
import { filterOptionsByText } from "#/components/Filter/FilterCombobox/filterQuery";
import type { FilterOption } from "#/components/Filter/FilterCombobox/types";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import type { OptionsQueryClient } from "#/utils/filters";

/**
 * Suggests AI providers, including deleted ones, matched by name or display
 * name. Options commit the provider name.
 */
export const getProviderFilterOptions = async (
	query: string,
	queryClient: OptionsQueryClient,
): Promise<readonly FilterOption[]> => {
	// The providers endpoint has no search, so filter here.
	const providers = await queryClient.fetchQuery(aiProvidersIncludingDeleted());
	const options = providers.map((provider) => ({
		label: provider.display_name,
		value: provider.name,
		startIcon: <ProviderIcon provider={provider.type} icon={provider.icon} />,
	}));
	return filterOptionsByText(options, query);
};
