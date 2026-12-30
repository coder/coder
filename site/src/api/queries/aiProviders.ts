import { type QueryClient, queryOptions } from "react-query";
import { API } from "#/api/api";
import {
	invalidateChatProviderDependentQueries,
	organizationAIModelsKey,
} from "#/api/queries/chats";
import type {
	AIModel,
	AIModelTokenPrices,
	AIProvider,
	ChatProviderConfig,
	CreateAIProviderRequest,
	TestAIProviderRequest,
	TestAIProviderResponse,
	UpdateAIProviderRequest,
} from "#/api/typesGenerated";

export const aiProvidersListKey = ["ai", "providers"] as const;

const aiModelPricesKey = ["ai", "model-prices"] as const;

export const aiModelPrices = (provider: string, model: string) =>
	queryOptions({
		queryKey: [...aiModelPricesKey, provider, model] as const,
		queryFn: () => API.experimental.getAIModelPrices({ provider, model }),
	});

/** Lists an organization's active AI Governance models. */
export const aiModels = (organizationId: string) =>
	queryOptions({
		queryKey: organizationAIModelsKey(organizationId),
		queryFn: (): Promise<readonly AIModel[]> =>
			API.experimental.getAIModels(organizationId),
	});

const aiModelKey = (organizationId: string, aiModelId: string) =>
	[...organizationAIModelsKey(organizationId), "model", aiModelId] as const;

/** Gets one AI Governance model, with the organization's price. */
export const aiModel = (organizationId: string, aiModelId: string) =>
	queryOptions({
		queryKey: aiModelKey(organizationId, aiModelId),
		queryFn: (): Promise<AIModel> =>
			API.experimental.getAIModel(organizationId, aiModelId),
		enabled: !!organizationId && !!aiModelId,
	});

type AIModelOrgPriceMutationArgs = {
	organizationId: string;
	aiModelId: string;
};

// The response is the updated model. Seed it so the page shows the saved price
// even if the refetch that follows fails, then refresh the organization's
// models.
const onAIModelOrgPriceChanged =
	(queryClient: QueryClient) =>
	async (
		model: AIModel,
		{ organizationId, aiModelId }: AIModelOrgPriceMutationArgs,
	) => {
		queryClient.setQueryData(aiModelKey(organizationId, aiModelId), model);
		await queryClient.invalidateQueries({
			queryKey: organizationAIModelsKey(organizationId),
		});
	};

/**
 * Sets the organization's price for an AI Governance model, which replaces
 * the site-wide price there.
 */
export const setAIModelOrgPrice = (queryClient: QueryClient) => ({
	mutationFn: ({
		organizationId,
		aiModelId,
		price,
	}: AIModelOrgPriceMutationArgs & { price: AIModelTokenPrices }) =>
		API.experimental.setAIModelOrgPrice(organizationId, aiModelId, price),
	onSuccess: onAIModelOrgPriceChanged(queryClient),
});

/** Removes the organization's price, so the site-wide price applies. */
export const deleteAIModelOrgPrice = (queryClient: QueryClient) => ({
	mutationFn: ({ organizationId, aiModelId }: AIModelOrgPriceMutationArgs) =>
		API.experimental.deleteAIModelOrgPrice(organizationId, aiModelId),
	onSuccess: onAIModelOrgPriceChanged(queryClient),
});

export const aiProviderKeyFor = (idOrName: string) =>
	[...aiProvidersListKey, idOrName] as const;

export const aiProvidersList = () => ({
	queryKey: aiProvidersListKey,
	queryFn: (): Promise<AIProvider[]> => API.getAIProviders(),
});

export const aiProvidersIncludingDeletedKey = [
	...aiProvidersListKey,
	{ include_deleted: true },
] as const;

/** Sessions and spend recorded under a deleted provider still need its label. */
export const aiProvidersIncludingDeleted = () => ({
	queryKey: aiProvidersIncludingDeletedKey,
	queryFn: (): Promise<AIProvider[]> =>
		API.getAIProviders({ include_deleted: true }),
});

const selectChatProviderConfigs = (
	providers: readonly AIProvider[],
): ChatProviderConfig[] =>
	providers.map((provider) => ({
		id: provider.id,
		provider: provider.type,
		display_name: provider.display_name || provider.type,
		icon: provider.icon,
		enabled: provider.enabled,
		has_api_key: provider.api_keys.length > 0,
		central_api_key_enabled: true,
		allow_user_api_key: true,
		allow_central_api_key_fallback: true,
		base_url: provider.base_url,
		source: "database",
		created_at: provider.created_at,
		updated_at: provider.updated_at,
	}));

export const chatProviderConfigs = () =>
	queryOptions({
		queryKey: aiProvidersListKey,
		queryFn: (): Promise<AIProvider[]> => API.getAIProviders(),
		select: selectChatProviderConfigs,
	});

export const aiProvider = (idOrName: string) => ({
	queryKey: aiProviderKeyFor(idOrName),
	queryFn: (): Promise<AIProvider> => API.getAIProvider(idOrName),
});

export const createAIProviderMutation = (queryClient: QueryClient) => ({
	mutationFn: (request: CreateAIProviderRequest): Promise<AIProvider> =>
		API.createAIProvider(request),
	onSuccess: async () => {
		await Promise.all([
			queryClient.invalidateQueries({ queryKey: aiProvidersListKey }),
			invalidateChatProviderDependentQueries(queryClient),
		]);
	},
});

export const updateAIProviderMutation = (
	queryClient: QueryClient,
	idOrName: string,
) => ({
	mutationFn: (request: UpdateAIProviderRequest): Promise<AIProvider> =>
		API.updateAIProvider(idOrName, request),
	onSuccess: async () => {
		await Promise.all([
			queryClient.invalidateQueries({ queryKey: aiProvidersListKey }),
			queryClient.invalidateQueries({
				queryKey: aiProviderKeyFor(idOrName),
			}),
			invalidateChatProviderDependentQueries(queryClient),
		]);
	},
});

export const testAIProviderMutation = () => ({
	mutationFn: (
		request: TestAIProviderRequest,
	): Promise<TestAIProviderResponse> => API.testAIProvider(request),
});

export const deleteAIProviderMutation = (
	queryClient: QueryClient,
	idOrName: string,
) => ({
	mutationFn: () => API.deleteAIProvider(idOrName),
	onSuccess: async () => {
		queryClient.removeQueries({ queryKey: aiProviderKeyFor(idOrName) });
		await Promise.all([
			queryClient.invalidateQueries({ queryKey: aiProvidersListKey }),
			invalidateChatProviderDependentQueries(queryClient),
		]);
	},
});
