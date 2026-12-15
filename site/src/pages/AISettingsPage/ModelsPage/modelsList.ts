import type {
	AIModel,
	AIModelState,
	AIProvider,
	ChatModel,
	Organization,
} from "#/api/typesGenerated";
import { extractFreeText } from "#/components/Filter/FilterCombobox/filterQuery";
import { parseFilterTokens } from "#/components/Filter/filterQuery";
import {
	ORGANIZATION_FILTER_KEY,
	PROVIDER_FILTER_KEY,
	STATE_FILTER_KEY,
} from "./components/ModelsFilter";

/** The models list filter, lowercased so keys and values ignore case. */
type ModelsFilterValues = {
	/** Organization names to list. Empty lists every organization. */
	organizations: readonly string[];
	/** Provider name to keep, or undefined for every provider. */
	provider: string | undefined;
	/** Lifecycle state to list. Defaults to active. */
	state: AIModelState;
	search: string;
};

/** Reads every organization, the last provider and state, and the free text, all lowercased. */
export const parseModelsFilter = (query: string): ModelsFilterValues => {
	const tokens = parseFilterTokens(query).map(({ key, value }) => ({
		key: key.toLowerCase(),
		value: value.toLowerCase(),
	}));
	return {
		organizations: tokens
			.filter(({ key }) => key === ORGANIZATION_FILTER_KEY)
			.map(({ value }) => value),
		provider: tokens.findLast(({ key }) => key === PROVIDER_FILTER_KEY)?.value,
		state:
			tokens.findLast(({ key }) => key === STATE_FILTER_KEY)?.value ===
			"retired"
				? "retired"
				: "active",
		search: extractFreeText(query, [
			ORGANIZATION_FILTER_KEY,
			PROVIDER_FILTER_KEY,
			STATE_FILTER_KEY,
		]).toLowerCase(),
	};
};

type ListFilter = Pick<ModelsFilterValues, "provider" | "search">;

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
 * Maps provider IDs to the names the provider filter matches. A live
 * provider can reuse a deleted provider's name, and the name then means only
 * the live provider, so its filter doesn't also list the deleted one's models.
 */
export const providerFilterNamesByID = (
	providers: readonly AIProvider[],
): ReadonlyMap<string, string> => {
	const liveNames = new Set(
		providers.filter((provider) => !provider.deleted).map(({ name }) => name),
	);
	return new Map(
		providers
			.filter((provider) => !provider.deleted || !liveNames.has(provider.name))
			.map((provider) => [provider.id, provider.name]),
	);
};

/**
 * Keeps the models whose provider name, if the filter sets one, is the
 * filter's provider and whose search fields contain the search text.
 */
const filterByProviderAndSearch = <T>(
	models: readonly T[],
	{ provider, search }: ListFilter,
	providerName: (model: T) => string | undefined,
	searchFields: (model: T) => readonly string[],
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
	providerLabelByModelID: ReadonlyMap<string, string>,
): readonly ChatModel[] =>
	filterByProviderAndSearch(
		models,
		filter,
		(model) => providerNameByID.get(model.ai_provider_id),
		(model) => [
			model.display_name,
			model.model,
			providerLabelByModelID.get(model.id) ?? "",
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
			model.display_name,
			model.model,
			model.provider.display_name || model.provider.name,
		],
	);

/**
 * Orders models by the labels their columns show: organization, then model
 * name (the display name, or the model ID without one), then provider.
 */
const sortByOrganizationModelProvider = <
	T extends { organization_id: string; model: string; display_name: string },
>(
	models: readonly T[],
	organizations: readonly Organization[],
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
			(a.display_name || a.model).localeCompare(b.display_name || b.model) ||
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
		(model) => model.provider.display_name || model.provider.name,
	);
