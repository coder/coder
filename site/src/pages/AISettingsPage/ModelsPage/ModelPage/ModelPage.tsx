import { isAxiosError } from "axios";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { Navigate, useParams, useSearchParams } from "react-router";
import {
	aiModel,
	deleteAIModelOrgPrice,
	setAIModelOrgPrice,
} from "#/api/queries/aiProviders";
import {
	chatModels,
	createChatModel,
	deleteChatModel,
	updateChatModel,
} from "#/api/queries/chats";
import { Loader } from "#/components/Loader/Loader";
import { pageTitle } from "#/utils/page";
import {
	CONFIGURATION_SEARCH_PARAM,
	splitModelQueryErrors,
	useOrganizationModels,
	useOrganizationModelsPath,
} from "../organizationModels";
import type { ModelPriceEditing } from "./components/ModelPricingSection";
import type { ConfigurationEditing } from "./configurationRequests";
import ModelPageView from "./ModelPageView";

/** Loads one AI Governance model and saves each section of its page on its own. */
const ModelPage: React.FC = () => {
	const { aiModelId } = useParams<{ aiModelId: string }>();
	const [searchParams] = useSearchParams();
	const queryClient = useQueryClient();
	const { organization, permissions } = useOrganizationModels();
	const modelsPath = useOrganizationModelsPath();

	const canChangeConfigurations = Boolean(
		permissions?.createChatModelConfigs ||
			permissions?.editChatModelConfigs ||
			permissions?.deleteChatModelConfigs ||
			permissions?.shareChatModelConfigs,
	);
	const modelQuery = useQuery(aiModel(organization.id, aiModelId ?? ""));
	// The organization's default configuration can serve another model, so it
	// comes from the Coder Agents list rather than this model.
	const chatModelsQuery = useQuery({
		...chatModels(organization.id),
		enabled: canChangeConfigurations && organization.id !== "",
	});
	const setPriceMutation = useMutation(setAIModelOrgPrice(queryClient));
	const removePriceMutation = useMutation(deleteAIModelOrgPrice(queryClient));
	const createConfigurationMutation = useMutation(createChatModel(queryClient));
	const updateConfigurationMutation = useMutation(updateChatModel(queryClient));
	const deleteConfigurationMutation = useMutation(deleteChatModel(queryClient));

	if (!aiModelId) {
		return <Navigate to={modelsPath} replace />;
	}

	if (modelQuery.isLoading || chatModelsQuery.isLoading) {
		return (
			<>
				<title>{pageTitle("Loading...", "AI settings")}</title>
				<Loader fullscreen />
			</>
		);
	}

	if (
		isAxiosError(modelQuery.error) &&
		(modelQuery.error.response?.status === 403 ||
			modelQuery.error.response?.status === 404)
	) {
		return <ModelPageView state="notFound" />;
	}

	const { loadError, refetchError } = splitModelQueryErrors(modelQuery);
	if (loadError) {
		return <ModelPageView state="error" error={loadError} />;
	}

	const model = modelQuery.data;
	if (!model) {
		return <ModelPageView state="notFound" />;
	}

	const priceEditing: ModelPriceEditing | undefined =
		permissions?.editAIModelConfigs
			? {
					onSave: (price) => {
						removePriceMutation.reset();
						setPriceMutation.mutate({
							organizationId: organization.id,
							aiModelId: model.id,
							price,
						});
					},
					onRemove: () => {
						setPriceMutation.reset();
						removePriceMutation.mutate({
							organizationId: organization.id,
							aiModelId: model.id,
						});
					},
					isSaving: setPriceMutation.isPending,
					isRemoving: removePriceMutation.isPending,
					error: setPriceMutation.error ?? removePriceMutation.error,
				}
			: undefined;

	// The model lists its configurations, so each change resolves only once the
	// mutation has refetched the model and it shows the change.
	const configurationEditing: ConfigurationEditing | undefined =
		canChangeConfigurations
			? {
					canCreate: Boolean(permissions?.createChatModelConfigs),
					canUpdate: Boolean(permissions?.editChatModelConfigs),
					canDelete: Boolean(permissions?.deleteChatModelConfigs),
					canShare: Boolean(permissions?.shareChatModelConfigs),
					organizationDefault: chatModelsQuery.data?.models.find(
						(configuration) => configuration.is_default,
					),
					organizationDefaultLoaded: chatModelsQuery.data !== undefined,
					onCreate: async (req) => {
						await createConfigurationMutation.mutateAsync({
							organizationId: organization.id,
							req,
						});
					},
					onUpdate: async (id, req) => {
						await updateConfigurationMutation.mutateAsync({
							organizationId: organization.id,
							modelId: id,
							req,
						});
					},
					onDelete: async (id) => {
						await deleteConfigurationMutation.mutateAsync({
							organizationId: organization.id,
							modelId: id,
						});
					},
				}
			: undefined;

	return (
		<ModelPageView
			state="loaded"
			model={model}
			organizationName={organization.display_name || organization.name}
			refetchError={refetchError ?? chatModelsQuery.error}
			priceEditing={priceEditing}
			configurationEditing={configurationEditing}
			openConfigurationId={
				searchParams.get(CONFIGURATION_SEARCH_PARAM) ?? undefined
			}
		/>
	);
};

export default ModelPage;
