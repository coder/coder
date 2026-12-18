import { isAxiosError } from "axios";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	Navigate,
	useNavigate,
	useParams,
	useSearchParams,
} from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import { aiModels } from "#/api/queries/aiProviders";
import {
	chatModel,
	chatModels,
	deleteChatModel,
	updateChatModel,
} from "#/api/queries/chats";
import { Loader } from "#/components/Loader/Loader";
import { toast } from "#/components/Toaster/toast";
import { deriveProviderStates } from "#/modules/aiModels/providerStates";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import {
	CONFIGURATION_SEARCH_PARAM,
	canUseAdminView,
	organizationAddModelPath,
	organizationAIModelPath,
	splitModelQueryErrors,
	useOrganizationModels,
	useOrganizationModelsPath,
} from "../organizationModels";
import UpdateModelPageView from "./UpdateModelPageView";

const UpdateModelPage: React.FC = () => {
	const { modelId } = useParams<{ modelId: string }>();
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const { organization, permissions, permissionsByOrganization } =
		useOrganizationModels();
	const { entitlements } = useDashboard();
	const modelsPath = useOrganizationModelsPath();

	const modelQuery = useQuery(chatModel(organization.id, modelId ?? ""));
	const organizationModelsQuery = useQuery(chatModels(organization.id));
	// Users who can read the organization's AI Governance models edit this
	// configuration on its model's page. Everyone else, such as members it's
	// shared with or deployments without the AI Governance license, keeps
	// this page.
	const [searchParams] = useSearchParams();
	const aiModelsEnabled = canUseAdminView(
		entitlements.features.aibridge.enabled,
		[organization],
		permissionsByOrganization,
	);
	const aiModelsQuery = useQuery({
		...aiModels(organization.id),
		enabled: aiModelsEnabled,
	});
	const updateMutation = useMutation(updateChatModel(queryClient));
	const deleteMutation = useMutation(deleteChatModel(queryClient));
	const models = organizationModelsQuery.data?.models ?? [];
	const providerStates = deriveProviderStates(
		models,
		organizationModelsQuery.data?.providers ?? [],
	);
	const { loadError, refetchError } = splitModelQueryErrors(
		modelQuery,
		organizationModelsQuery,
	);
	const model = modelQuery.data;
	const currentDefaultModel = models.find((model) => model.is_default);

	const [providerKeyOverride, setProviderKeyOverride] = useState<string | null>(
		null,
	);
	const selectedProviderState =
		(providerKeyOverride
			? providerStates.find((ps) => ps.key === providerKeyOverride)
			: undefined) ??
		providerStates.find((ps) => ps.models.some((m) => m.id === modelId)) ??
		null;

	if (!modelId) {
		return <Navigate to={modelsPath} replace />;
	}

	// A cached list can predate a configuration created moments ago, so the
	// redirect waits for a list fetched since the page opened. Otherwise the
	// edit form could show and then be replaced mid-edit.
	const aiModelsPending =
		aiModelsEnabled &&
		!aiModelsQuery.isFetchedAfterMount &&
		!aiModelsQuery.isError;
	if (
		modelQuery.isLoading ||
		organizationModelsQuery.isLoading ||
		aiModelsPending
	) {
		return (
			<>
				<title>{pageTitle("Loading...", "AI settings")}</title>
				<Loader fullscreen />
			</>
		);
	}

	if (
		modelQuery.error &&
		isAxiosError(modelQuery.error) &&
		(modelQuery.error.response?.status === 403 ||
			modelQuery.error.response?.status === 404)
	) {
		return <UpdateModelPageView state="notFound" />;
	}

	if (loadError) {
		return <UpdateModelPageView state="error" error={loadError} />;
	}

	if (!model) {
		return <UpdateModelPageView state="notFound" />;
	}

	// ChatModel has no AI Governance model ID, so match on provider and model.
	// If the list fails or has no match, this page still works.
	const governanceModel = aiModelsQuery.data?.find(
		(candidate) =>
			candidate.provider.id === model.ai_provider_id &&
			candidate.model === model.model,
	);
	if (governanceModel) {
		const params = new URLSearchParams(searchParams);
		params.set(CONFIGURATION_SEARCH_PARAM, model.id);
		return (
			<Navigate
				to={organizationAIModelPath(organization, governanceModel.id, params)}
				replace
			/>
		);
	}

	return (
		<UpdateModelPageView
			state="loaded"
			model={model}
			refetchError={refetchError}
			currentDefaultModel={currentDefaultModel}
			providerStates={providerStates}
			selectedProviderState={selectedProviderState}
			onProviderChange={setProviderKeyOverride}
			isSaving={updateMutation.isPending}
			isDeleting={deleteMutation.isPending}
			canCreateModel={permissions?.createChatModelConfigs ?? false}
			canUpdateModel={permissions?.editChatModelConfigs ?? false}
			canShareModel={permissions?.shareChatModelConfigs ?? false}
			canDeleteModel={permissions?.deleteChatModelConfigs ?? false}
			onUpdateModel={async (id, req) => {
				try {
					const updated = await updateMutation.mutateAsync({
						organizationId: organization.id,
						modelId: id,
						req,
					});
					toast.success(
						`Model "${updated.display_name || updated.model}" updated.`,
					);
					await navigate(modelsPath);
				} catch (error) {
					toast.error(getErrorMessage(error, "Failed to update model."), {
						description: getErrorDetail(error),
					});
				}
			}}
			onDeleteModel={async (id) => {
				try {
					await deleteMutation.mutateAsync({
						organizationId: organization.id,
						modelId: id,
					});
					toast.success(
						`Model "${model.display_name || model.model}" deleted.`,
					);
					await navigate(modelsPath, { replace: true });
				} catch (error) {
					toast.error(getErrorMessage(error, "Failed to delete model."));
				}
			}}
			onDuplicate={() => {
				if (!selectedProviderState) return;
				void navigate(
					organizationAddModelPath(
						organization,
						new URLSearchParams({
							provider: selectedProviderState.key,
							duplicate: model.id,
						}),
					),
				);
			}}
			onToggleEnabled={(enabled) => {
				updateMutation.mutate(
					{
						organizationId: organization.id,
						modelId: model.id,
						req: { enabled },
					},
					{
						onSuccess: () => {
							toast.success(
								`Model "${model.display_name || model.model}" ${
									enabled ? "enabled" : "disabled"
								}.`,
							);
						},
						onError: (error) => {
							toast.error(getErrorMessage(error, "Failed to update model."));
						},
					},
				);
			}}
		/>
	);
};

export default UpdateModelPage;
