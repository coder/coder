import type { AIProvider, ChatModel, Organization } from "#/api/typesGenerated";
import { extractFreeText } from "#/components/Filter/FilterCombobox/filterQuery";
import { parseFilterTokens } from "#/components/Filter/filterQuery";
import {
	ORGANIZATION_FILTER_KEY,
	PROVIDER_FILTER_KEY,
} from "./components/ModelsFilter";

/** The models list filter, lowercased so keys and values ignore case. */
type ModelsFilterValues = {
	/** Organization names to list. Empty lists every organization. */
	organizations: readonly string[];
	/** Provider name to keep, or undefined for every provider. */
	provider: string | undefined;
	search: string;
};

/** Reads every organization, the last provider, and the free text, all lowercased. */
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
		search: extractFreeText(query, [
			ORGANIZATION_FILTER_KEY,
			PROVIDER_FILTER_KEY,
		]).toLowerCase(),
	};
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
 * Keeps the models on the filter's provider, matched by provider name, whose
 * display name, model ID, or provider label contains the search text.
 */
export const filterModels = (
	models: readonly ChatModel[],
	{ provider, search }: Pick<ModelsFilterValues, "provider" | "search">,
	providerNameByID: ReadonlyMap<string, string>,
	providerLabelByModelID: ReadonlyMap<string, string>,
): readonly ChatModel[] =>
	models.filter((model) => {
		if (
			provider !== undefined &&
			providerNameByID.get(model.ai_provider_id)?.toLowerCase() !== provider
		) {
			return false;
		}
		if (search.length === 0) {
			return true;
		}
		return [
			model.display_name,
			model.model,
			providerLabelByModelID.get(model.id) ?? "",
		]
			.join(" ")
			.toLowerCase()
			.includes(search);
	});

/**
 * Orders models by the labels their columns show: organization, then model
 * name (the display name, or the model ID without one), then provider.
 */
export const sortModels = (
	models: readonly ChatModel[],
	organizations: readonly Organization[],
	providerLabelByID: ReadonlyMap<string, string>,
): ChatModel[] => {
	const organizationLabelByID = new Map(
		organizations.map((org) => [org.id, org.display_name || org.name]),
	);
	return models.toSorted((a, b) => {
		const aOrganization = organizationLabelByID.get(a.organization_id) ?? "";
		const bOrganization = organizationLabelByID.get(b.organization_id) ?? "";
		const aProvider = providerLabelByID.get(a.ai_provider_id) ?? "";
		const bProvider = providerLabelByID.get(b.ai_provider_id) ?? "";
		return (
			aOrganization.localeCompare(bOrganization) ||
			(a.display_name || a.model).localeCompare(b.display_name || b.model) ||
			aProvider.localeCompare(bProvider)
		);
	});
};
