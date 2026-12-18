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
import type { AIModel } from "#/api/typesGenerated";
import { Loader } from "#/components/Loader/Loader";
import type { OrganizationPermissions } from "#/modules/permissions/organizations";
import { pageTitle } from "#/utils/page";
import {
	CONFIGURATION_SEARCH_PARAM,
	isForbiddenOrNotFoundError,
	splitModelQueryErrors,
	useOrganizationModels,
	useOrganizationModelsPath,
} from "../organizationModels";
import type { ModelPriceEditing } from "./components/ModelPricingSection";
import type { ConfigurationEditing } from "./configurationRequests";
import ModelPageView, { type ModelPageUnloadedState } from "./ModelPageView";

/** Loads one AI Governance model and saves each section of its page on its own. */
const ModelPage: React.FC = () => {
	const { aiModelId = "" } = useParams<{ aiModelId: string }>();
	const [searchParams] = useSearchParams();
	const { organization, permissions } = useOrganizationModels();
	const modelsPath = useOrganizationModelsPath();
	const modelQuery = useQuery(aiModel(organization.id, aiModelId));
	const priceEditing = useModelPriceEditing(
		organization.id,
		aiModelId,
		Boolean(permissions?.editAIModelConfigs),
	);
	const configurations = useConfigurationEditing(organization.id, permissions);

	if (!aiModelId) {
		return <Navigate to={modelsPath} replace />;
	}
	if (modelQuery.isLoading || configurations.isLoading) {
		return (
			<>
				<title>{pageTitle("Loading...", "AI settings")}</title>
				<Loader fullscreen />
			</>
		);
	}
	const page = modelPageState(modelQuery);
	if (page.state !== "loaded") {
		return <ModelPageView {...page} />;
	}

	return (
		<ModelPageView
			state="loaded"
			model={page.model}
			organizationName={organization.display_name || organization.name}
			refetchError={page.refetchError ?? configurations.error}
			priceEditing={priceEditing}
			configurationEditing={configurations.editing}
			openConfigurationId={
				searchParams.get(CONFIGURATION_SEARCH_PARAM) ?? undefined
			}
		/>
	);
};

/**
 * The page state for the model query. A refetch error keeps the last loaded
 * model on screen, and a model the user can't read is shown as not found.
 */
const modelPageState = (query: {
	data: AIModel | undefined;
	error: unknown;
}):
	| ModelPageUnloadedState
	| { state: "loaded"; model: AIModel; refetchError: unknown } => {
	if (isForbiddenOrNotFoundError(query.error)) {
		return { state: "notFound" };
	}
	const { loadError, refetchError } = splitModelQueryErrors(query);
	if (loadError) {
		return { state: "error", error: loadError };
	}
	return query.data
		? { state: "loaded", model: query.data, refetchError }
		: { state: "notFound" };
};

const useModelPriceEditing = (
	organizationId: string,
	aiModelId: string,
	canEdit: boolean,
): ModelPriceEditing | undefined => {
	const queryClient = useQueryClient();
	const setPriceMutation = useMutation(setAIModelOrgPrice(queryClient));
	const removePriceMutation = useMutation(deleteAIModelOrgPrice(queryClient));
	if (!canEdit) {
		return undefined;
	}
	return {
		onSave: (price) => {
			removePriceMutation.reset();
			setPriceMutation.mutate({ organizationId, aiModelId, price });
		},
		onRemove: () => {
			setPriceMutation.reset();
			removePriceMutation.mutate({ organizationId, aiModelId });
		},
		isSaving: setPriceMutation.isPending,
		isRemoving: removePriceMutation.isPending,
		error: setPriceMutation.error ?? removePriceMutation.error,
	};
};

// The model lists its configurations, so each change resolves only once the
// mutation has refetched the model and it shows the change.
const useConfigurationEditing = (
	organizationId: string,
	permissions: OrganizationPermissions | undefined,
): {
	editing: ConfigurationEditing | undefined;
	isLoading: boolean;
	error: unknown;
} => {
	const queryClient = useQueryClient();
	const canChange =
		permissions !== undefined && canChangeConfigurations(permissions);
	// The organization's default configuration can serve another model, so it
	// comes from the Coder Agents list rather than this model.
	const chatModelsQuery = useQuery({
		...chatModels(organizationId),
		enabled: canChange && organizationId !== "",
	});
	const createMutation = useMutation(createChatModel(queryClient));
	const updateMutation = useMutation(updateChatModel(queryClient));
	const deleteMutation = useMutation(deleteChatModel(queryClient));
	const state = {
		isLoading: chatModelsQuery.isLoading,
		error: chatModelsQuery.error,
	};
	if (!canChange) {
		return { ...state, editing: undefined };
	}
	return {
		...state,
		editing: {
			canCreate: permissions.createChatModelConfigs,
			canUpdate: permissions.editChatModelConfigs,
			canDelete: permissions.deleteChatModelConfigs,
			canShare: permissions.shareChatModelConfigs,
			organizationDefault: chatModelsQuery.data?.models.find(
				(configuration) => configuration.is_default,
			),
			organizationDefaultLoaded: chatModelsQuery.data !== undefined,
			onCreate: async (req) => {
				await createMutation.mutateAsync({ organizationId, req });
			},
			onUpdate: async (id, req) => {
				await updateMutation.mutateAsync({ organizationId, modelId: id, req });
			},
			onDelete: async (id) => {
				await deleteMutation.mutateAsync({ organizationId, modelId: id });
			},
		},
	};
};

const canChangeConfigurations = (permissions: OrganizationPermissions) =>
	permissions.createChatModelConfigs ||
	permissions.editChatModelConfigs ||
	permissions.deleteChatModelConfigs ||
	permissions.shareChatModelConfigs;

export default ModelPage;
