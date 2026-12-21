import {
	MockChatModelProviderDescriptor,
	MockCompactionOrganization,
	MockPersonalClaudeChatModel,
} from "#/testHelpers/chatModels";
import { getCompactionCatalog } from "./compactionModels";

type CatalogInput = Parameters<typeof getCompactionCatalog>[0];

/** Builds a catalog with no organization overrides unless supplied. */
export const catalogFor = (
	models: CatalogInput["models"],
	{
		organizations = [MockCompactionOrganization],
		providers = [
			MockChatModelProviderDescriptor,
			{
				...MockChatModelProviderDescriptor,
				id: MockPersonalClaudeChatModel.ai_provider_id,
				type: "anthropic",
				display_name: "Anthropic",
			},
		],
		overrides = organizations.map(() => ({
			data: { overrides: [] },
			error: null,
			isPending: false,
		})),
	}: Partial<Omit<CatalogInput, "models">> = {},
) => getCompactionCatalog({ models, organizations, providers, overrides });
