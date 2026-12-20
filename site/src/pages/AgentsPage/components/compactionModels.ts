import countBy from "lodash/countBy";
import type { UseQueryResult } from "react-query";
import type * as TypesGen from "#/api/typesGenerated";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import { resolveCompactionTriggersByOrganization } from "../utils/compactionTriggers";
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
		"data" | "error"
	>[];
};

/** Overrides follow the organization order passed to useQueries. */
export const getCompactionCatalog = (input: CatalogInput) => {
	const { organizations, overrides } = input;
	const models = input.models.filter((model) => model.enabled);
	const providerInfoByID = providerInfoByIDFromDescriptors(input.providers);
	const { triggersByOrganizationID, loadErrors } =
		resolveCompactionTriggersByOrganization(
			organizations.map(({ id }, index) => ({
				organizationID: id,
				data: overrides[index].data,
				error: overrides[index].error,
			})),
			models,
			providerInfoByID,
		);

	const providers = deriveProviderStates(models, input.providers).filter(
		(state) => state.models.length > 0,
	);
	const providerCounts = countBy(providers, "label");
	const providerLabels = new Map(
		providers.map(({ providerDescriptor: { id }, label }) => [
			id,
			providerCounts[label] > 1 ? `${id.slice(0, 8)} (${label})` : label,
		]),
	);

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
		let detail = label;
		if (providerLabelCounts[entry.providerLabelKey] > 1) {
			detail += ` · ${model.model}`;
		}
		if (modelCounts[entry.modelKey] > 1) {
			detail += ` (${model.id.slice(0, 8)})`;
		}
		return {
			...model,
			name,
			detail,
			showDetail: nameCounts[entry.nameKey] > 1,
			target: `${name} (${detail})`,
		};
	});

	return {
		enabledModels: rows,
		organizations,
		providerInfoByID,
		compactionTriggersByOrganizationID: triggersByOrganizationID,
		compactionTriggerLoadErrors: loadErrors,
	};
};

/** Model labels and organization settings for the compaction table. */
export type CompactionCatalog = ReturnType<typeof getCompactionCatalog>;

/** A model with the labels needed to distinguish its row. */
export type CompactionModel = CompactionCatalog["enabledModels"][number];
