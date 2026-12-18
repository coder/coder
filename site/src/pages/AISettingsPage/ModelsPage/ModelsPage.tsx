import { useQueries, useQuery } from "react-query";
import { useSearchParams } from "react-router";
import { aiProvidersIncludingDeleted } from "#/api/queries/aiProviders";
import { chatModels } from "#/api/queries/chats";
import { useFilter } from "#/components/Filter/Filter";
import { stringifyFilter } from "#/components/Filter/filterQuery";
import { listedOrganizations } from "#/components/Filter/organizationOptions";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import { ORGANIZATION_FILTER_KEY } from "./components/ModelsFilter";
import ModelsPageView, { MODELS_PAGE_PARAM } from "./ModelsPageView";
import { parseModelsFilter, sortModels } from "./modelsList";
import {
	addModelOrganizationFor,
	useOrganizationModels,
} from "./organizationModels";

/**
 * The page waits for the providers request only when the provider filter is
 * set, because only that filter needs provider names.
 */
const isModelsPageLoading = (
	modelQueries: readonly { isLoading: boolean }[],
	providersLoading: boolean,
	query: string,
): boolean =>
	modelQueries.some((modelQuery) => modelQuery.isLoading) ||
	(providersLoading && parseModelsFilter(query).provider !== undefined);

const ModelsPage: React.FC = () => {
	const {
		organization,
		accessibleOrganizations,
		permissions,
		permissionsByOrganization,
	} = useOrganizationModels();
	const { showOrganizations } = useDashboard();
	const [searchParams, setSearchParams] = useSearchParams();
	const filter = useFilter({
		fallbackFilter: showOrganizations
			? stringifyFilter({ [ORGANIZATION_FILTER_KEY]: organization.name })
			: "",
		searchParams,
		onSearchParamsChange: (next) => {
			next.delete(MODELS_PAGE_PARAM);
			setSearchParams(next, { replace: true });
		},
	});
	const organizationFilter = showOrganizations
		? parseModelsFilter(filter.query).organizations
		: [];
	const selectedOrganizations = listedOrganizations(
		organizationFilter,
		accessibleOrganizations,
	);
	const addModelOrganization = addModelOrganizationFor(
		organization,
		permissions,
		selectedOrganizations,
		permissionsByOrganization,
	);
	const modelQueries = useQueries({
		queries: selectedOrganizations.map((org) => chatModels(org.id)),
	});
	// The chat models response has provider IDs but not names, which the
	// provider filter commits.
	const providersQuery = useQuery(aiProvidersIncludingDeleted());
	const providerNameByID = new Map(
		(providersQuery.data ?? []).map((provider) => [provider.id, provider.name]),
	);

	// AI providers are deployment-wide, so each organization lists the same ones.
	const providers = [
		...new Map(
			modelQueries
				.flatMap((modelQuery) => modelQuery.data?.providers ?? [])
				.map((provider) => [provider.id, provider]),
		).values(),
	];
	const providerTypeByID = new Map(
		providers.map((provider) => [provider.id, provider.type]),
	);
	const unsortedModels = modelQueries.flatMap(
		(modelQuery) => modelQuery.data?.models ?? [],
	);
	const providerStates = deriveProviderStates(unsortedModels, providers);
	const models = sortModels(
		unsortedModels,
		selectedOrganizations,
		new Map(providerStates.map((state) => [state.key, state.label])),
	);

	// The layout reports failed organizations above the page, so the page only
	// reports the providers request.
	const hasData = modelQueries.some(
		(modelQuery) => modelQuery.data !== undefined,
	);
	const loadError = hasData ? null : providersQuery.error;
	const modelsFailed =
		!hasData && modelQueries.some((modelQuery) => modelQuery.error);

	return (
		<>
			<title>{pageTitle("Models", "AI settings")}</title>

			<ModelsPageView
				filter={filter}
				showOrganizations={showOrganizations}
				isLoading={isModelsPageLoading(
					modelQueries,
					providersQuery.isLoading,
					filter.query,
				)}
				loadError={loadError}
				modelsFailed={modelsFailed}
				partialError={loadError ? null : providersQuery.error}
				models={models}
				providerStates={providerStates}
				providerTypeByID={providerTypeByID}
				providerNameByID={providerNameByID}
				organizationFilterMatchesNone={
					organizationFilter.length > 0 && selectedOrganizations.length === 0
				}
				addModelOrganization={addModelOrganization}
			/>
		</>
	);
};

export default ModelsPage;
