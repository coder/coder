import { useQueries, useQuery } from "react-query";
import { useSearchParams } from "react-router";
import { aiProvidersIncludingDeleted } from "#/api/queries/aiProviders";
import { chatModels } from "#/api/queries/chats";
import { useFilter } from "#/components/Filter/Filter";
import { stringifyFilter } from "#/components/Filter/filterQuery";
import {
	MODELS_PAGE_PARAM,
	ORGANIZATION_FILTER_KEY,
} from "#/modules/aiModels/ModelsFilter";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import ModelsPageView from "./ModelsPageView";
import {
	listedOrganizations,
	parseModelsFilter,
	sortModels,
} from "./modelsList";
import {
	addModelOrganizationFor,
	useOrganizationModels,
} from "./organizationModels";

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
		searchParams,
		fallbackFilter: stringifyFilter({
			[ORGANIZATION_FILTER_KEY]: showOrganizations
				? organization.name
				: undefined,
		}),
		onSearchParamsChange: (next) => {
			next.delete(MODELS_PAGE_PARAM);
			setSearchParams(next, { replace: true });
		},
	});
	const filters = parseModelsFilter(filter.query);
	const organizationFilter = showOrganizations ? filters.organizations : [];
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
	const isLoading =
		modelQueries.some((query) => query.isLoading) ||
		(filters.provider !== undefined && providersQuery.isLoading);
	const providerNameByID = new Map(
		providersQuery.data?.map((provider) => [provider.id, provider.name]),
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
				isLoading={isLoading}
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
