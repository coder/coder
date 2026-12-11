import { type QueryClient, queryOptions } from "react-query";
import { API } from "#/api/api";
import { invalidateChatProviderDependentQueries } from "#/api/queries/chats";
import type {
	AIModel,
	AIModelState,
	AIModelTokenPrices,
	AIProvider,
	ChatProviderConfig,
	CreateAIProviderRequest,
	UpdateAIProviderRequest,
} from "#/api/typesGenerated";

export const aiProvidersListKey = ["ai", "providers"] as const;

const aiModelPricesKey = ["ai", "model-prices"] as const;

export const aiModelPrices = (provider: string, model: string) =>
	queryOptions({
		queryKey: [...aiModelPricesKey, provider, model] as const,
		queryFn: () => API.experimental.getAIModelPrices({ provider, model }),
	});

const aiModelsKeyPrefix = ["ai", "models"] as const;

const aiModelsKey = (organizationId: string, state: AIModelState) =>
	[...aiModelsKeyPrefix, organizationId, state] as const;

export const aiModels = (organizationId: string, state: AIModelState) =>
	queryOptions({
		queryKey: aiModelsKey(organizationId, state),
		queryFn: (): Promise<readonly AIModel[]> =>
			API.experimental.getAIModels(organizationId, state),
		enabled: !!organizationId,
	});

const aiModelKey = (organizationId: string, aiModelId: string) =>
	[...aiModelsKeyPrefix, organizationId, "model", aiModelId] as const;

export const aiModel = (organizationId: string, aiModelId: string) =>
	queryOptions({
		queryKey: aiModelKey(organizationId, aiModelId),
		queryFn: (): Promise<AIModel> =>
			API.experimental.getAIModel(organizationId, aiModelId),
		enabled: !!organizationId && !!aiModelId,
	});

/**
 * Refreshes every AI Governance model list and single model. Call it after
 * changes made through other APIs too, such as a Coder Agents configuration.
 */
export const invalidateAIModels = (queryClient: QueryClient) =>
	queryClient.invalidateQueries({ queryKey: aiModelsKeyPrefix });

type AIModelOrgPriceMutationArgs = {
	organizationId: string;
	aiModelId: string;
};

// The response is the updated model. Seed it so the page shows the saved price
// even if the refetch that follows fails, then refresh the lists.
const onAIModelOrgPriceChanged =
	(queryClient: QueryClient) =>
	async (
		model: AIModel,
		{ organizationId, aiModelId }: AIModelOrgPriceMutationArgs,
	) => {
		queryClient.setQueryData(aiModelKey(organizationId, aiModelId), model);
		await invalidateAIModels(queryClient);
	};

export const setAIModelOrgPrice = (queryClient: QueryClient) => ({
	mutationFn: ({
		organizationId,
		aiModelId,
		price,
	}: AIModelOrgPriceMutationArgs & { price: AIModelTokenPrices }) =>
		API.experimental.setAIModelOrgPrice(organizationId, aiModelId, price),
	onSuccess: onAIModelOrgPriceChanged(queryClient),
});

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
