import type { ChatModel, Organization } from "#/api/typesGenerated";
import { parseModelFilterQuery } from "#/modules/aiModels/ModelsFilter";
import type { ProviderState } from "#/modules/aiModels/providerStates";

/** The admin list accepts only the last provider selected. */
export const parseModelsFilter = (query: string) => {
	const { organizations, providers, search } = parseModelFilterQuery(query);
	return { organizations, provider: providers.at(-1), search };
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
 * Keeps the models on the filter's provider, matched by provider name, whose
 * display name, model ID, or provider label contains the search text.
 */
export const filterModels = (
	models: readonly ChatModel[],
	{ provider, search }: ReturnType<typeof parseModelsFilter>,
	providerNameByID: ReadonlyMap<string, string>,
	providerByID: ReadonlyMap<string, ProviderState>,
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
			providerByID.get(model.ai_provider_id)?.label,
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
