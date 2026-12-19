import countBy from "lodash/countBy";
import type { ChatModel, Organization } from "#/api/typesGenerated";
import { getOrganizationLabel } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { parseModelFilterQuery } from "#/modules/aiModels/ModelsFilter";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { formatProviderLabel } from "#/utils/aiProviders";
import type { resolveCompactionTriggersByOrganization } from "../utils/compactionTriggers";
import { getModelLabel, type ProviderInfo } from "../utils/modelOptions";

/** Models and organization overrides available to the current user. */
export type CompactionCatalog = ReturnType<
	typeof resolveCompactionTriggersByOrganization
> & {
	models: readonly ChatModel[];
	organizations: readonly Organization[];
	providerInfoByID: ReadonlyMap<string, ProviderInfo>;
};

const getProviderOptions = (
	models: readonly ChatModel[],
	providerInfoByID: CompactionCatalog["providerInfoByID"],
) => {
	const providerIDs = new Set(models.map((model) => model.ai_provider_id));
	const providers = [...providerInfoByID].filter(([id]) => providerIDs.has(id));
	const providerName = (info: ProviderInfo) =>
		info.displayName || formatProviderLabel(info.provider);
	const nameCounts = countBy(providers, ([, info]) => providerName(info));

	return providers.map(([id, info]) => {
		const name = providerName(info);
		const label = nameCounts[name] > 1 ? `${id.slice(0, 8)} (${name})` : name;

		return {
			value: id,
			label,
			appliedLabel: `provider:${label}`,
			startIcon: <ProviderIcon provider={info.provider} icon={info.icon} />,
		};
	});
};

/** Resolve duplicate names before filtering so labels stay stable across pages. */
export const getCompactionModels = (catalog: CompactionCatalog) => {
	const models = catalog.models.filter((model) => model.enabled);
	const orgIDs = new Set(models.map((model) => model.organization_id));
	const organizations = catalog.organizations
		.filter((org) => orgIDs.has(org.id))
		.map((org) => {
			const label = getOrganizationLabel(org, catalog.organizations);
			// Put the unique name first so it survives truncation on narrow screens.
			if (org.display_name && label !== org.display_name) {
				return { ...org, display_name: `${org.name} (${org.display_name})` };
			}
			return { ...org, display_name: label };
		});
	const multiOrg = organizations.length > 1;
	const byOrg = new Map(organizations.map((org) => [org.id, org]));
	const unavailable = new Map(
		catalog.loadErrors.map(({ organizationID }) => [
			organizationID,
			byOrg.get(organizationID)?.display_name ?? organizationID,
		]),
	);

	const providerOptions = getProviderOptions(models, catalog.providerInfoByID);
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
			catalog.providerInfoByID.get(model.ai_provider_id) ?? {};
		const organization = byOrg.get(model.organization_id);
		const orgName = organization?.display_name ?? model.organization_id;

		let detail = label;
		if (providerLabelCounts[entry.providerLabelKey] > 1) {
			detail += ` · ${model.model}`;
		}
		if (modelCounts[entry.modelKey] > 1) {
			detail += ` (${model.id.slice(0, 8)})`;
		}

		const target = `${name} (${detail})`;
		return {
			model,
			name,
			organization,
			orgName,
			provider,
			icon,
			detail,
			multiOrg,
			showDetail: nameCounts[entry.nameKey] > 1,
			label: `${name} compaction threshold for ${orgName} (${detail})`,
			target: multiOrg ? `${target} in ${orgName}` : target,
			trigger: catalog.triggersByOrganizationID.get(model.organization_id),
			overrideLoadFailed: unavailable.has(model.organization_id),
			search: [name, model.model, orgName, organization?.name, label, provider]
				.join(" ")
				.toLowerCase(),
		};
	});

	const filterOrganizations = multiOrg ? organizations : undefined;
	return { filterOrganizations, providerOptions, rows, unavailable };
};

/** An enabled model with its unambiguous display labels. */
export type CompactionModel = ReturnType<
	typeof getCompactionModels
>["rows"][number];

/** For matches with the same provider and model, list the default organization first. */
export const filterCompactionModels = (
	rows: readonly CompactionModel[],
	query: string,
) => {
	const { organizations, providers, search } = parseModelFilterQuery(query);
	const words = search.split(" ");
	const matchesSelection = (selection: readonly string[], value = "") =>
		selection.length === 0 || selection.includes(value.toLowerCase());

	const matches = rows.filter(
		(row) =>
			matchesSelection(organizations, row.organization?.name) &&
			matchesSelection(providers, row.model.ai_provider_id) &&
			words.every((word) => row.search.includes(word)),
	);

	const defaultPriority = (row: CompactionModel) =>
		row.organization?.is_default ? 1 : 0;
	return matches.sort((a, b) => {
		if (a.provider !== b.provider) {
			return a.provider < b.provider ? -1 : 1;
		}
		if (a.model.model !== b.model.model) {
			return a.model.model < b.model.model ? -1 : 1;
		}
		return (
			defaultPriority(b) - defaultPriority(a) ||
			a.orgName.localeCompare(b.orgName)
		);
	});
};
