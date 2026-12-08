import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	type NavigateFunction,
	useNavigate,
	useSearchParams,
} from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	type CreateAIModelMutationArgs,
	createAIModel,
} from "#/api/queries/aiModels";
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

type AIModelCreationOptions = {
	aibridgeEnabled: boolean;
	permissions: OrganizationPermissions | undefined;
	organization: TypesGen.Organization;
	chatModels: readonly TypesGen.ChatModel[];
	createModel: (args: CreateAIModelMutationArgs) => Promise<TypesGen.AIModel>;
	navigate: NavigateFunction;
};

/**
 * Props for the new model form, or undefined when the user lacks the aibridge
 * feature or the AI model config create permission. The page then keeps the
 * Coder Agents form.
 */
const aiModelCreationFor = ({
	aibridgeEnabled,
	permissions,
	organization,
	chatModels,
	createModel,
	navigate,
}: AIModelCreationOptions) => {
	if (!aibridgeEnabled || !permissions?.createAIModelConfigs) {
		return undefined;
	}
	const onCreate = async (req: TypesGen.CreateAIModelRequest) => {
		try {
			const created = await createModel({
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
		chatModels,
		canAddConfigurations: permissions.createChatModelConfigs,
		onCreate,
	};
};

const AddModelPage: React.FC = () => {
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const [searchParams] = useSearchParams();
	const providerKey = searchParams.get("provider") ?? "";
	const duplicateId = searchParams.get("duplicate");
	const { organization, permissions, requestedOrganizationDenied } =
		useOrganizationModels();

	const organizationModelsQuery = useQuery(chatModels(organization.id));
	const createMutation = useMutation(createChatModel(queryClient));
	const createWithAIModelMutation = useMutation(
		createChatModelWithAIModel(queryClient),
	);
	const createAIModelMutation = useMutation(createAIModel(queryClient));
	const models = organizationModelsQuery.data?.models ?? [];
	const aiModelCreation = aiModelCreationFor({
		aibridgeEnabled: Boolean(useFeatureVisibility().aibridge),
		permissions,
		organization,
		chatModels: models,
		createModel: createAIModelMutation.mutateAsync,
		navigate,
	});
	const createsAIModel = aiModelCreation !== undefined;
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

			<RequirePermission
				isFeatureVisible={
					(permissions?.createChatModelConfigs ?? false) || createsAIModel
				}
			>
				<AddModelPageView
					isLoading={organizationModelsQuery.isLoading}
					loadError={loadError}
					refetchError={refetchError}
					providerStates={providerStates}
					selectedProviderState={selectedProviderState}
					duplicateSourceModel={duplicateSourceModel}
					currentDefaultModel={currentDefaultModel}
					isSaving={
						createMutation.isPending ||
						createWithAIModelMutation.isPending ||
						createAIModelMutation.isPending
					}
					aiModelCreation={aiModelCreation}
					onProviderChange={(key) => {
						const next = new URLSearchParams(searchParams);
						next.set("provider", key);
						void navigate(organizationAddModelPath(organization, next), {
							replace: true,
						});
					}}
					onCreateModel={async (req) => {
						const args = { organizationId: organization.id, req };
						try {
							const { model: created, setDefaultError } = createsAIModel
								? await createWithAIModelMutation.mutateAsync(args)
								: { model: await createMutation.mutateAsync(args) };
							const name = created.display_name || created.model;
							if (setDefaultError === undefined) {
								toast.success(`Model "${name}" added.`);
							} else {
								toast.warning(
									`Model "${name}" added, but not set as the default.`,
									{ description: getErrorDetail(setDefaultError) },
								);
							}
							await navigate(organizationModelPath(organization, created.id));
						} catch (error) {
							toast.error(getErrorMessage(error, "Failed to add model."), {
								description: getErrorDetail(error),
							});
						}
					}}
				/>
			</RequirePermission>
		</>
	);
};

export default AddModelPage;
