import countBy from "lodash/countBy";
import groupBy from "lodash/groupBy";
import type { UseQueryResult } from "react-query";
import type * as TypesGen from "#/api/typesGenerated";
import { getOrganizationLabel } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { parseModelFilterQuery } from "#/modules/aiModels/ModelsFilter";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import {
	compactionOverrideModelConfigID,
	resolveOrganizationCompactionTrigger,
} from "../utils/compactionTriggers";
import {
	getModelLabel,
	providerInfoByIDFromDescriptors,
} from "../utils/modelOptions";

type CatalogInput = {
	models: readonly TypesGen.ChatModel[];
	organizations: readonly TypesGen.Organization[];
	providers: readonly TypesGen.ChatModelProviderDescriptor[];
	overrides: readonly Pick<
		UseQueryResult<TypesGen.ChatModelOverridesResponse>,
		"data" | "error" | "isPending"
	>[];
};

/** Each override result belongs to the organization at the same index. */
export const getCompactionCatalog = (input: CatalogInput) => {
	const models = input.models.filter((model) => model.enabled);
	const providerInfoByID = providerInfoByIDFromDescriptors(input.providers);
	const modelsByOrg: Partial<Record<string, TypesGen.ChatModel[]>> = groupBy(
		models,
		"organization_id",
	);
	const organizations = input.organizations.flatMap((org, index) => {
		const configs = modelsByOrg[org.id];
		if (!configs) return [];

		const label = getOrganizationLabel(org, input.organizations);
		const { data, error, isPending } = input.overrides[index];
		return {
			...org,
			// Put the unique name first so it survives truncation on narrow screens.
			display_name:
				org.display_name && label !== org.display_name
					? `${org.name} (${org.display_name})`
					: label,
			trigger: resolveOrganizationCompactionTrigger(
				compactionOverrideModelConfigID(data),
				configs,
				providerInfoByID,
			),
			isPending,
			// Warn only if there is no cached override response.
			error: data ? null : error,
		};
	});
	const multiOrg = organizations.length > 1;
	const byOrg = new Map(organizations.map((org) => [org.id, org]));

	const providers = deriveProviderStates(models, input.providers).filter(
		(state) => state.models.length > 0,
	);
	const providerCounts = countBy(providers, "label");
	const providerOptions = providers.map((state) => {
		const { id, type, icon } = state.providerDescriptor;
		const name = state.label;
		const label =
			providerCounts[name] > 1 ? `${id.slice(0, 8)} (${name})` : name;
		return {
			value: id,
			label,
			appliedLabel: `provider:${label}`,
			startIcon: <ProviderIcon provider={type} icon={icon} />,
		};
	});
	const providerLabels = new Map(
		providerOptions.map(({ value, label }) => [value, label]),
	);

	// Add detail only when the shorter label would be ambiguous in this organization.
	const labels = models.map((model) => {
		const name = getModelLabel(model);
		const label = providerLabels.get(model.ai_provider_id) ?? "Unknown";
		const identity = [model.organization_id, name];
		const nameKey = JSON.stringify(identity);
		const providerLabelKey = JSON.stringify([...identity, label]);
		const modelKey = JSON.stringify([...identity, label, model.model]);
		return { model, name, label, nameKey, providerLabelKey, modelKey };
	});
	const nameCounts = countBy(labels, "nameKey");
	const providerLabelCounts = countBy(labels, "providerLabelKey");
	const modelCounts = countBy(labels, "modelKey");

	const rows = labels.map((entry) => {
		const { model, name, label } = entry;
		const { provider = "", icon } =
			providerInfoByID.get(model.ai_provider_id) ?? {};
		const organization = byOrg.get(model.organization_id);
		const orgLabel = organization?.display_name ?? model.organization_id;

		let detail = label;
		if (providerLabelCounts[entry.providerLabelKey] > 1) {
			detail += ` · ${model.model}`;
		}
		if (modelCounts[entry.modelKey] > 1) {
			detail += ` (${model.id.slice(0, 8)})`;
		}

		const modelLabel = `${name} (${detail})`;
		return {
			model,
			name,
			organization,
			orgLabel,
			provider,
			icon,
			detail,
			multiOrg,
			showDetail: nameCounts[entry.nameKey] > 1,
			label: `${name} compaction threshold for ${orgLabel} (${detail})`,
			modelLabel: multiOrg ? `${modelLabel} in ${orgLabel}` : modelLabel,
			search: [name, model.model, orgLabel, organization?.name, label, provider]
				.join(" ")
				.toLowerCase(),
		};
	});

	return {
		filterOrganizations: multiOrg ? organizations : undefined,
		providerOptions,
		rows,
		unavailable: organizations.filter((org) => org.error !== null),
		isPending: organizations.some((org) => org.isPending),
	};
};

/** Enabled models with stable labels and organization compaction estimates. */
export type CompactionCatalog = ReturnType<typeof getCompactionCatalog>;

/** A model row before personal edits are applied. */
export type CompactionModel = CompactionCatalog["rows"][number];

/** For matches with the same provider and model, list the default organization first. */
export const filterCompactionModels = (
	rows: readonly CompactionModel[],
	query: string,
) => {
	const { organizations, providers, search } = parseModelFilterQuery(query);
	const words = search.split(" ");
	const matchesSelection = (
		selection: readonly string[],
		value: string | undefined,
	) =>
		selection.length === 0 ||
		(value !== undefined && selection.includes(value.toLowerCase()));

	const matches = rows.filter(
		(row) =>
			matchesSelection(organizations, row.organization?.name) &&
			matchesSelection(providers, row.model.ai_provider_id) &&
			words.every((word) => row.search.includes(word)),
	);

	const defaultPriority = (row: CompactionModel) =>
		row.organization?.is_default ? 1 : 0;
	return matches.sort(
		(a, b) =>
			a.provider.localeCompare(b.provider) ||
			a.model.model.localeCompare(b.model.model) ||
			defaultPriority(b) - defaultPriority(a) ||
			a.orgLabel.localeCompare(b.orgLabel),
	);
};
