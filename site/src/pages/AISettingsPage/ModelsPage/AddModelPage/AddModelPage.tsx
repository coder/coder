import { useMutation, useQuery, useQueryClient } from "react-query";
import { useNavigate, useSearchParams } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import { createAIModel } from "#/api/queries/aiProviders";
import {
	chatModels,
	createChatModel,
	createChatModelWithAIModel,
} from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import {
	canManageProviderModels,
	deriveProviderStates,
} from "#/modules/aiModels/providerStates";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import type { OrganizationPermissions } from "#/modules/permissions/organizations";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { pageTitle } from "#/utils/page";
import {
	organizationAddModelPath,
	organizationModelPath,
	organizationModelsPath,
	splitModelQueryErrors,
	useOrganizationModels,
} from "../organizationModels";
import AddModelPageView from "./AddModelPageView";

/**
 * Saves the Coder Agents form, toasts the outcome and opens the new model.
 * With the aibridge feature and the AI model config create permission, the
 * save also creates the AI Governance model. A failure to set the default
 * keeps the model and shows a warning.
 */
const useChatModelSave = (
	organization: TypesGen.Organization,
	permissions: OrganizationPermissions | undefined,
) => {
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const createMutation = useMutation(createChatModel(queryClient));
	const createWithAIModelMutation = useMutation(
		createChatModelWithAIModel(queryClient),
	);
	const createsAIModel =
		Boolean(useFeatureVisibility().aibridge) &&
		(permissions?.createAIModelConfigs ?? false);

	const save = async (req: TypesGen.CreateChatModelRequest) => {
		const args = { organizationId: organization.id, req };
		try {
			const { model: created, setDefaultError } = createsAIModel
				? await createWithAIModelMutation.mutateAsync(args)
				: { model: await createMutation.mutateAsync(args) };
			const name = created.display_name || created.model;
			if (setDefaultError === undefined) {
				toast.success(`Model "${name}" added.`);
			} else {
				toast.warning(`Model "${name}" added, but not set as the default.`, {
					description: getErrorDetail(setDefaultError),
				});
			}
			await navigate(organizationModelPath(organization, created.id));
		} catch (error) {
			toast.error(getErrorMessage(error, "Failed to add model."), {
				description: getErrorDetail(error),
			});
		}
	};

	return {
		save,
		createsAIModel,
		isSaving: createMutation.isPending || createWithAIModelMutation.isPending,
	};
};

type AIModelSaveOptions = {
	/** From useChatModelSave: the user can create AI Governance models. */
	createsAIModel: boolean;
	permissions: OrganizationPermissions | undefined;
	organization: TypesGen.Organization;
	chatModels: readonly TypesGen.ChatModel[];
};

/**
 * Saves the new model form, which creates the AI Governance model, its price
 * and its Coder Agents configurations. formProps is undefined when the user
 * lacks the aibridge feature or the AI model config create permission, so the
 * page keeps the Coder Agents form. canAddModels says whether the user can
 * add a model with either form.
 */
const useAIModelSave = ({
	createsAIModel,
	permissions,
	organization,
	chatModels,
}: AIModelSaveOptions) => {
	const canAddConfigurations = permissions?.createChatModelConfigs ?? false;
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const createMutation = useMutation(createAIModel(queryClient));
	const onCreate = async (req: TypesGen.CreateAIModelRequest) => {
		try {
			const created = await createMutation.mutateAsync({
				organizationId: organization.id,
				req,
			});
			toast.success(
				`Model "${created.display_name || created.model}" created.`,
			);
			await navigate(organizationModelsPath(organization));
		} catch (error) {
			toast.error(getErrorMessage(error, "Failed to create model."), {
				description: getErrorDetail(error),
			});
		}
	};
	return {
		isSaving: createMutation.isPending,
		canAddModels: canAddConfigurations || createsAIModel,
		formProps: createsAIModel
			? { chatModels, canAddConfigurations, onCreate }
			: undefined,
	};
};

const AddModelPage: React.FC = () => {
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const providerKey = searchParams.get("provider") ?? "";
	const duplicateId = searchParams.get("duplicate");
	const { organization, permissions, requestedOrganizationDenied } =
		useOrganizationModels();

	const organizationModelsQuery = useQuery(chatModels(organization.id));
	const chatModelSave = useChatModelSave(organization, permissions);
	const models = organizationModelsQuery.data?.models ?? [];
	const aiModelSave = useAIModelSave({
		createsAIModel: chatModelSave.createsAIModel,
		permissions,
		organization,
		chatModels: models,
	});
	const providerStates = deriveProviderStates(
		models,
		organizationModelsQuery.data?.providers ?? [],
	);
	const { loadError, refetchError } = splitModelQueryErrors(
		organizationModelsQuery,
	);

	if (requestedOrganizationDenied) {
		return (
			<>
				<title>{pageTitle("Add model", "AI settings")}</title>
				<RequirePermission isFeatureVisible={false} />
			</>
		);
	}

	const selectedProviderState = providerKey
		? (providerStates.find((ps) => ps.key === providerKey) ?? null)
		: (providerStates.find(canManageProviderModels) ?? null);
	const duplicateSourceModel = duplicateId
		? models.find((m) => m.id === duplicateId)
		: undefined;
	const currentDefaultModel = models.find((m) => m.is_default);

	return (
		<>
			<title>{pageTitle("Add model", "AI settings")}</title>

			<RequirePermission isFeatureVisible={aiModelSave.canAddModels}>
				<AddModelPageView
					isLoading={organizationModelsQuery.isLoading}
					loadError={loadError}
					refetchError={refetchError}
					providerStates={providerStates}
					selectedProviderState={selectedProviderState}
					duplicateSourceModel={duplicateSourceModel}
					currentDefaultModel={currentDefaultModel}
					isSaving={chatModelSave.isSaving || aiModelSave.isSaving}
					aiModelCreation={aiModelSave.formProps}
					onProviderChange={(key) => {
						const next = new URLSearchParams(searchParams);
						next.set("provider", key);
						void navigate(organizationAddModelPath(organization, next), {
							replace: true,
						});
					}}
					onCreateModel={chatModelSave.save}
				/>
			</RequirePermission>
		</>
	);
};

export default AddModelPage;
