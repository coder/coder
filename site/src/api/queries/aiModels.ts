import { type QueryClient, queryOptions } from "react-query";
import { API } from "#/api/api";
import { organizationChatModelsKey } from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";

const organizationAIModelsKey = (organizationId: string) =>
	["organization", organizationId, "ai", "models"] as const;

/** The key of the organization's AI Governance models for one provider and model. */
export const aiModelLookupKey = (
	organizationId: string,
	providerId: string,
	model: string,
) =>
	[
		...organizationAIModelsKey(organizationId),
		{ provider_id: providerId, model },
	] as const;

/** The organization's AI Governance models for one provider and model. */
export const aiModelLookup = (
	organizationId: string,
	providerId: string,
	model: string,
) =>
	queryOptions({
		queryKey: aiModelLookupKey(organizationId, providerId, model),
		queryFn: () =>
			API.experimental.getAIModels(organizationId, {
				provider_id: providerId,
				model,
			}),
	});

/** The arguments of the `createAIModel` mutation. */
export type CreateAIModelMutationArgs = {
	organizationId: string;
	req: TypesGen.CreateAIModelRequest;
};

/**
 * Creates an AI Governance model with its price and Coder Agents
 * configurations in one save.
 */
export const createAIModel = (queryClient: QueryClient) => ({
	mutationFn: ({ organizationId, req }: CreateAIModelMutationArgs) =>
		API.experimental.createAIModel(organizationId, req),
	onSettled: async (
		_data: unknown,
		_error: unknown,
		{ organizationId }: CreateAIModelMutationArgs,
	) => {
		// A 409 means the lookup is stale, so refresh it on failure too.
		await Promise.all([
			queryClient.invalidateQueries({
				queryKey: organizationAIModelsKey(organizationId),
			}),
			queryClient.invalidateQueries({
				queryKey: organizationChatModelsKey(organizationId),
			}),
		]);
	},
});
