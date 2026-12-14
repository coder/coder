import { useQueries, useQuery } from "react-query";
import { useSearchParams } from "react-router";
import {
	aiModels,
	aiProvidersIncludingDeleted,
} from "#/api/queries/aiProviders";
import { chatModels } from "#/api/queries/chats";
import type { ChatModelProviderDescriptor } from "#/api/typesGenerated";
import { useFilter } from "#/components/Filter/Filter";
import { stringifyFilter } from "#/components/Filter/filterQuery";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import { ORGANIZATION_FILTER_KEY } from "./components/ModelsFilter";
import ModelsPageView, { MODELS_PAGE_PARAM } from "./ModelsPageView";
import { parseModelsFilter, sortAIModels, sortModels } from "./modelsList";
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
	const { entitlements, showOrganizations } = useDashboard();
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
	const parsedFilter = parseModelsFilter(filter.query);
	const organizationFilter = showOrganizations
		? parsedFilter.organizations
		: [];
	const selectedOrganizations =
		organizationFilter.length === 0
			? accessibleOrganizations
			: accessibleOrganizations.filter((org) =>
					organizationFilter.includes(org.name.toLowerCase()),
				);
	// The admin view needs the AI Governance license, whose endpoints refuse
	// requests without it, and AI Governance read access in every listed
	// organization, so one table never mixes the two kinds of rows.
	const isAdminView =
		entitlements.features.aibridge.enabled &&
		selectedOrganizations.length > 0 &&
		selectedOrganizations.every(
			(org) => permissionsByOrganization?.[org.id]?.viewAIModelConfigs,
		);
	// Add model targets a listed organization: the active one when it is
	// listed and allows it, otherwise the first listed one that does.
	const addModelOrganization =
		permissions?.createChatModelConfigs &&
		selectedOrganizations.some((org) => org.id === organization.id)
			? organization
			: creatableModelOrganizations(
					selectedOrganizations,
					permissionsByOrganization,
				)[0];
	const modelQueries = useQueries({
		queries: selectedOrganizations.map((org) => chatModels(org.id)),
	});
	const aiModelQueries = useQueries({
		queries: isAdminView
			? selectedOrganizations.map((org) => aiModels(org.id, parsedFilter.state))
			: [],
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
	const models = sortModels(
		modelQueries.flatMap((modelQuery) => modelQuery.data?.models ?? []),
		selectedOrganizations,
		providerTypeByID,
	);
	const aiModelList = sortAIModels(
		aiModelQueries.flatMap((query) => query.data ?? []),
		selectedOrganizations,
	);
	const providerStates = deriveProviderStates(models, providers);

	// The layout reports organizations whose Coder Agents models failed to
	// load, so the page reports the providers request and, in the admin view,
	// the AI Governance models requests.
	const listQueries = isAdminView ? aiModelQueries : modelQueries;
	const hasData = listQueries.some((query) => query.data !== undefined);
	const aiModelsError = aiModelQueries.find((query) => query.error)?.error;
	const loadError = hasData ? null : (aiModelsError ?? providersQuery.error);
	const modelsFailed = !hasData && listQueries.some((query) => query.error);

	return (
		<>
			<title>{pageTitle("Models", "AI settings")}</title>

			<ModelsPageView
				filter={filter}
				showOrganizations={showOrganizations}
				isLoading={
					listQueries.some((query) => query.isLoading) ||
					providersQuery.isLoading
				}
				loadError={loadError}
				modelsFailed={modelsFailed}
				partialError={
					loadError ? null : (aiModelsError ?? providersQuery.error)
				}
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
