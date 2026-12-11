import type {
	AIModel,
	AIModelState,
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
 * Keeps the models on the filter's provider whose display name, model ID, or
 * provider label contains the search text.
 */
export const filterAIModels = (
	models: readonly AIModel[],
	{ provider, search }: Pick<ModelsFilterValues, "provider" | "search">,
): readonly AIModel[] =>
	models.filter((model) => {
		if (
			provider !== undefined &&
			model.provider.name.toLowerCase() !== provider
		) {
			return false;
		}
		if (search.length === 0) {
			return true;
		}
		return [model.display_name, model.model, model.provider.display_name]
			.join(" ")
			.toLowerCase()
			.includes(search);
	});

/**
 * Orders models by the organization label the Organization column shows, then
 * provider type, then model ID.
 */
export const sortModels = (
	models: readonly ChatModel[],
	organizations: readonly Organization[],
	providerTypeByID: ReadonlyMap<string, string>,
): ChatModel[] => {
	const organizationLabelByID = new Map(
		organizations.map((org) => [org.id, org.display_name || org.name]),
	);
	return models.toSorted((a, b) => {
		const aOrganization = organizationLabelByID.get(a.organization_id) ?? "";
		const bOrganization = organizationLabelByID.get(b.organization_id) ?? "";
		const aProvider = providerTypeByID.get(a.ai_provider_id) ?? "";
		const bProvider = providerTypeByID.get(b.ai_provider_id) ?? "";
		return (
			aOrganization.localeCompare(bOrganization) ||
			aProvider.localeCompare(bProvider) ||
			a.model.localeCompare(b.model)
		);
	});
};

/**
 * Orders models by the organization label the Organization column shows, then
 * provider type, then model ID.
 */
export const sortAIModels = (
	models: readonly AIModel[],
	organizations: readonly Organization[],
): AIModel[] => {
	const organizationLabelByID = new Map(
		organizations.map((org) => [org.id, org.display_name || org.name]),
	);
	return models.toSorted((a, b) => {
		const aOrganization = organizationLabelByID.get(a.organization_id) ?? "";
		const bOrganization = organizationLabelByID.get(b.organization_id) ?? "";
		const aProvider = a.provider.type;
		const bProvider = b.provider.type;
		return (
			aOrganization.localeCompare(bOrganization) ||
			aProvider.localeCompare(bProvider) ||
			a.model.localeCompare(b.model)
		);
	});
};
