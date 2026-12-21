import type { AIModel, ChatModel, Organization } from "#/api/typesGenerated";
import { parseModelFilterQuery } from "#/modules/aiModels/ModelsFilter";
import type { ProviderState } from "#/modules/aiModels/providerStates";

/** The admin list accepts only the last provider selected. */
export const parseModelsFilter = (query: string) => {
	const { organizations, providers, search } = parseModelFilterQuery(query);
	return { organizations, provider: providers.at(-1), search };
};

type ListFilter = Pick<
	ReturnType<typeof parseModelsFilter>,
	"provider" | "search"
>;

/**
 * The name an AI Governance model shows: its display name, else the display
 * name its Coder Agents configurations share, else its model ID. Models
 * created by Coder Agents configurations have no display name of their own.
 */
export const aiModelDisplayName = (model: AIModel): string => {
	if (model.display_name) {
		return model.display_name;
	}
	const configurationNames = new Set(
		model.coder_agents_configurations
			.map((configuration) => configuration.display_name)
			.filter(Boolean),
	);
	const [sharedName] = configurationNames;
	return configurationNames.size === 1 ? sharedName : model.model;
};

/**
 * The organizations the list shows: those the organization filter names, or
 * every accessible one when it names none.
 */
export const listedOrganizations = (
	organizationFilter: readonly string[],
	accessibleOrganizations: readonly Organization[],
): readonly Organization[] =>
	organizationFilter.length === 0
		? accessibleOrganizations
		: accessibleOrganizations.filter((org) =>
				organizationFilter.includes(org.name.toLowerCase()),
			);

/**
 * Keeps the models whose provider name, if the filter sets one, is the
 * filter's provider and whose search fields contain the search text.
 */
const filterByProviderAndSearch = <T>(
	models: readonly T[],
	{ provider, search }: ListFilter,
	providerName: (model: T) => string | undefined,
	searchFields: (model: T) => readonly (string | undefined)[],
): readonly T[] =>
	models.filter((model) => {
		if (
			provider !== undefined &&
			providerName(model)?.toLowerCase() !== provider
		) {
			return false;
		}
		if (search.length === 0) {
			return true;
		}
		return searchFields(model).join(" ").toLowerCase().includes(search);
	});

/**
 * Keeps the models on the filter's provider, matched by provider name, whose
 * display name, model ID, or provider label contains the search text.
 */
export const filterModels = (
	models: readonly ChatModel[],
	filter: ListFilter,
	providerNameByID: ReadonlyMap<string, string>,
	providerByID: ReadonlyMap<string, ProviderState>,
): readonly ChatModel[] =>
	filterByProviderAndSearch(
		models,
		filter,
		(model) => providerNameByID.get(model.ai_provider_id),
		(model) => [
			model.display_name,
			model.model,
			providerByID.get(model.ai_provider_id)?.label,
		],
	);

/**
 * Keeps the models on the filter's provider, matched by provider name, whose
 * display name, model ID, or provider label contains the search text.
 */
export const filterAIModels = (
	models: readonly AIModel[],
	filter: ListFilter,
): readonly AIModel[] =>
	filterByProviderAndSearch(
		models,
		filter,
		(model) => model.provider.name,
		(model) => [
			aiModelDisplayName(model),
			model.model,
			model.provider.display_name || model.provider.name,
		],
	);

/**
 * Orders models by the labels their columns show: organization, then model
 * name, then provider.
 */
const sortByOrganizationModelProvider = <T extends { organization_id: string }>(
	models: readonly T[],
	organizations: readonly Organization[],
	modelLabel: (model: T) => string,
	providerLabel: (model: T) => string,
): T[] => {
	const organizationLabelByID = new Map(
		organizations.map((org) => [org.id, org.display_name || org.name]),
	);
	return models.toSorted((a, b) => {
		const aOrganization = organizationLabelByID.get(a.organization_id) ?? "";
		const bOrganization = organizationLabelByID.get(b.organization_id) ?? "";
		return (
			aOrganization.localeCompare(bOrganization) ||
			modelLabel(a).localeCompare(modelLabel(b)) ||
			providerLabel(a).localeCompare(providerLabel(b))
		);
	});
};

/** Orders Coder Agents models for the list. See sortByOrganizationModelProvider. */
export const sortModels = (
	models: readonly ChatModel[],
	organizations: readonly Organization[],
	providerLabelByID: ReadonlyMap<string, string>,
): ChatModel[] =>
	sortByOrganizationModelProvider(
		models,
		organizations,
		(model) => model.display_name || model.model,
		(model) => providerLabelByID.get(model.ai_provider_id) ?? "",
	);

/** Orders AI Governance models for the list. See sortByOrganizationModelProvider. */
export const sortAIModels = (
	models: readonly AIModel[],
	organizations: readonly Organization[],
): AIModel[] =>
	sortByOrganizationModelProvider(
		models,
		organizations,
		aiModelDisplayName,
		(model) => model.provider.display_name || model.provider.name,
	);
