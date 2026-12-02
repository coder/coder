import { useQueries, useQuery } from "react-query";
import { useSearchParams } from "react-router";
import { aiProvidersIncludingDeleted } from "#/api/queries/aiProviders";
import { chatModels } from "#/api/queries/chats";
import type { ChatModelProviderDescriptor } from "#/api/typesGenerated";
import { useFilter } from "#/components/Filter/Filter";
import {
	parseFilterTokens,
	stringifyFilter,
} from "#/components/Filter/filterQuery";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import { ORGANIZATION_FILTER_KEY } from "./components/ModelsFilter";
import ModelsPageView, { MODELS_PAGE_PARAM } from "./ModelsPageView";
import {
	creatableModelOrganizations,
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
		? parseFilterTokens(filter.query)
				.filter(({ key }) => key.toLowerCase() === ORGANIZATION_FILTER_KEY)
				.map(({ value }) => value.toLowerCase())
		: [];
	const selectedOrganizations =
		organizationFilter.length === 0
			? accessibleOrganizations
			: accessibleOrganizations.filter((org) =>
					organizationFilter.includes(org.name.toLowerCase()),
				);
	const creatableOrganizations = creatableModelOrganizations(
		accessibleOrganizations,
		permissionsByOrganization,
	);
	const organizationNameByID = new Map(
		selectedOrganizations.map((org) => [org.id, org.name]),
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
	const providersByID = new Map<string, ChatModelProviderDescriptor>();
	for (const modelQuery of modelQueries) {
		for (const provider of modelQuery.data?.providers ?? []) {
			providersByID.set(provider.id, provider);
		}
	}
	const providers = [...providersByID.values()];
	const providerTypeByID = new Map(
		providers.map((provider) => [provider.id, provider.type]),
	);
	const models = modelQueries
		.flatMap((modelQuery) => modelQuery.data?.models ?? [])
		.toSorted((a, b) => {
			const aOrganization = organizationNameByID.get(a.organization_id) ?? "";
			const bOrganization = organizationNameByID.get(b.organization_id) ?? "";
			const aProvider = providerTypeByID.get(a.ai_provider_id) ?? "";
			const bProvider = providerTypeByID.get(b.ai_provider_id) ?? "";
			return (
				aOrganization.localeCompare(bOrganization) ||
				aProvider.localeCompare(bProvider) ||
				a.model.localeCompare(b.model)
			);
		});
	const providerStates = deriveProviderStates(models, providers);

	// A failed organization only hides the table when no organization loaded.
	const error =
		modelQueries.find((modelQuery) => modelQuery.error)?.error ??
		providersQuery.error;
	const hasData = modelQueries.some(
		(modelQuery) => modelQuery.data !== undefined,
	);
	const loadError = hasData ? null : error;

	return (
		<>
			<title>{pageTitle("Models", "AI settings")}</title>

			<ModelsPageView
				filter={filter}
				showOrganizations={showOrganizations}
				isLoading={
					modelQueries.some((modelQuery) => modelQuery.isLoading) ||
					providersQuery.isLoading
				}
				loadError={loadError}
				partialError={loadError ? null : error}
				models={models}
				providerStates={providerStates}
				providerTypeByID={providerTypeByID}
				providerNameByID={providerNameByID}
				hasOrganizationFilter={organizationFilter.length > 0}
				addModelOrganization={
					permissions?.createChatModelConfigs
						? organization
						: creatableOrganizations[0]
				}
			/>
		</>
	);
};

export default ModelsPage;
