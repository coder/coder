import { useQueries, useQuery } from "react-query";
import { useSearchParams } from "react-router";
import {
	aiModels,
	aiProvidersIncludingDeleted,
} from "#/api/queries/aiProviders";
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
	sortAIModels,
	sortModels,
} from "./modelsList";
import {
	addModelOrganizationFor,
	canUseAdminView,
	useOrganizationModels,
} from "./organizationModels";

type ListQuery = { data?: unknown; error: unknown };

/**
 * The errors the page reports. The layout reports organizations whose Coder
 * Agents models failed to load, so the page reports the providers request
 * and, in the admin view, the AI Governance models requests.
 */
const listLoadState = (
	listQueries: readonly ListQuery[],
	aiModelQueries: readonly ListQuery[],
	providersError: unknown,
) => {
	const hasData = listQueries.some((query) => query.data !== undefined);
	const error =
		aiModelQueries.find((query) => query.error)?.error ?? providersError;
	return {
		loadError: hasData ? null : error,
		modelsFailed: !hasData && listQueries.some((query) => query.error),
		partialError: hasData ? error : null,
	};
};

const ModelsPage: React.FC = () => {
	const {
		organization,
		accessibleOrganizations,
		permissions,
		permissionsByOrganization,
	} = useOrganizationModels();
	const { entitlements, showOrganizations } = useDashboard();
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
	const isAdminView = canUseAdminView(
		entitlements.features.aibridge.enabled,
		selectedOrganizations,
		permissionsByOrganization,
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
	const aiModelQueries = useQueries({
		queries: isAdminView
			? selectedOrganizations.map((org) => aiModels(org.id))
			: [],
	});
	// The chat models response has provider IDs but not names, which the
	// provider filter commits.
	const providersQuery = useQuery(aiProvidersIncludingDeleted());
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
	const aiModelList = sortAIModels(
		aiModelQueries.flatMap((query) => query.data ?? []),
		selectedOrganizations,
	);

	const listQueries = isAdminView ? aiModelQueries : modelQueries;
	// Only the provider filter needs provider names, so the page waits for
	// the providers request only when it is set.
	const isLoading =
		listQueries.some((query) => query.isLoading) ||
		(filters.provider !== undefined && providersQuery.isLoading);
	const { loadError, modelsFailed, partialError } = listLoadState(
		listQueries,
		aiModelQueries,
		providersQuery.error,
	);

	return (
		<>
			<title>{pageTitle("Models", "AI settings")}</title>

			<ModelsPageView
				filter={filter}
				showOrganizations={showOrganizations}
				isLoading={isLoading}
				loadError={loadError}
				modelsFailed={modelsFailed}
				partialError={partialError}
				models={models}
				isAdminView={isAdminView}
				aiModels={aiModelList}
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
