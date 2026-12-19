import countBy from "lodash/countBy";
import type { ChatModel, Organization } from "#/api/typesGenerated";
import { getOrganizationLabel } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { parseModelFilters } from "#/modules/aiModels/ModelsFilter";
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

const providerLabel = (p: ProviderInfo) =>
	p.displayName || formatProviderLabel(p.provider);

/** Resolve duplicate names before filtering so labels stay stable across pages. */
export const getCompactionModels = (catalog: CompactionCatalog) => {
	const { organizations, providerInfoByID } = catalog;
	const models = catalog.models.filter((model) => model.enabled);
	const orgIDs = new Set(models.map((m) => m.organization_id));
	const orgs = organizations
		.filter((org) => orgIDs.has(org.id))
		.map((org) => {
			const label = getOrganizationLabel(org, organizations);
			// Put the unique name first so it survives truncation on narrow screens.
			const display =
				org.display_name && label !== org.display_name
					? `${org.name} (${org.display_name})`
					: label;
			return { ...org, display_name: display };
		});
	const byOrg = new Map(orgs.map((org) => [org.id, org]));
	const unavailable = new Map(
		catalog.loadErrors.map(({ organizationID }) => [
			organizationID,
			byOrg.get(organizationID)?.display_name ?? organizationID,
		]),
	);
	const ids = new Set(models.map((m) => m.ai_provider_id));
	const providers = [...providerInfoByID].filter(([id]) => ids.has(id));
	const labels = countBy(providers, ([, provider]) => providerLabel(provider));
	const options = providers.map(([value, provider]) => {
		const name = providerLabel(provider);
		const label = labels[name] > 1 ? `${value.slice(0, 8)} (${name})` : name;
		return {
			value,
			label,
			appliedLabel: `provider:${label}`,
			startIcon: (
				<ProviderIcon provider={provider.provider} icon={provider.icon} />
			),
		};
	});
	const byProvider = new Map(options.map(({ value, label }) => [value, label]));
	const entries = models.map((model) => {
		const name = getModelLabel(model);
		const label = byProvider.get(model.ai_provider_id) ?? "Unknown";
		const key = `${model.organization_id}:${name}`;
		const source = JSON.stringify([key, label]);
		const config = JSON.stringify([key, label, model.model]);
		return { model, name, label, key, source, config };
	});
	const names = countBy(entries, (entry) => entry.key);
	const sources = countBy(entries, (entry) => entry.source);
	const configs = countBy(entries, (entry) => entry.config);
	const rows = entries.map(({ model, name, label, key, source, config }) => {
		const { provider = "", icon } =
			providerInfoByID.get(model.ai_provider_id) ?? {};
		const organization = byOrg.get(model.organization_id);
		const orgName = organization?.display_name ?? model.organization_id;
		let detail = label;
		if (sources[source] > 1) detail += ` · ${model.model}`;
		if (configs[config] > 1) detail += ` (${model.id.slice(0, 8)})`;
		const target = `${name} (${detail})`;
		return {
			model,
			name,
			organization,
			orgName,
			provider,
			icon,
			detail,
			multiOrg: orgs.length > 1,
			showDetail: names[key] > 1,
			label: `${name} compaction threshold for ${orgName} (${detail})`,
			target: orgs.length > 1 ? `${target} in ${orgName}` : target,
			trigger: catalog.triggersByOrganizationID.get(model.organization_id),
			overrideLoadFailed: unavailable.has(model.organization_id),
			search: [name, model.model, orgName, organization?.name, label, provider]
				.join(" ")
				.toLowerCase(),
		};
	});
	return { orgs, options, rows, unavailable };
};

/** An enabled model with its unambiguous display labels. */
export type CompactionModel = ReturnType<
	typeof getCompactionModels
>["rows"][number];

/** For matches with the same provider and model, list the default organization first. */
export const filterCompactionModels = (
	rows: readonly CompactionModel[],
	query: string,
	defaultOrg: string,
) => {
	const { organizations, providers, search } = parseModelFilters(query);
	const words = search.split(" ");
	const matchesSelection = (selection: readonly string[], value = "") =>
		selection.length === 0 || selection.includes(value.toLowerCase());
	return rows
		.filter(
			(row) =>
				matchesSelection(organizations, row.organization?.name) &&
				matchesSelection(providers, row.model.ai_provider_id) &&
				words.every((word) => row.search.includes(word)),
		)
		.sort((a, b) => {
			if (a.provider !== b.provider) return a.provider < b.provider ? -1 : 1;
			if (a.model.model !== b.model.model)
				return a.model.model < b.model.model ? -1 : 1;
			const priority =
				Number(b.organization?.name === defaultOrg) -
				Number(a.organization?.name === defaultOrg);
			return priority || a.orgName.localeCompare(b.orgName);
		});
};
