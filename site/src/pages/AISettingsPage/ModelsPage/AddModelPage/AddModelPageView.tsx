import { useLocation, useNavigate, useSearchParams } from "react-router";
import type * as TypesGen from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { OrganizationField } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import type { ProviderState } from "#/modules/aiModels/providerStates";
import { CreateModelForm } from "../components/CreateModelForm";
import { ModelForm } from "../components/ModelForm";
import { ModelFormBackLink } from "../components/ModelFormHeader";
import {
	creatableModelOrganizations,
	selectModelOrganizationPath,
	useOrganizationModels,
} from "../organizationModels";

type AddModelPageViewProps = {
	isLoading: boolean;
	loadError: unknown;
	refetchError: unknown;
	providerStates: readonly ProviderState[];
	selectedProviderState: ProviderState | null;
	duplicateSourceModel?: TypesGen.ChatModel;
	currentDefaultModel?: TypesGen.ChatModel;
	isSaving: boolean;
	onProviderChange: (providerKey: string) => void;
	onCreateModel: (req: TypesGen.CreateChatModelRequest) => Promise<unknown>;
	/**
	 * When set, renders `CreateModelForm` instead of `ModelForm`, unless the
	 * user duplicates a model and can create Coder Agents configurations.
	 */
	aiModelCreation?: {
		chatModels: readonly TypesGen.ChatModel[];
		canAddConfigurations: boolean;
		canSetPrice: boolean;
		onCreate: (req: TypesGen.CreateAIModelRequest) => Promise<void>;
	};
};

type AddModelFormProps = Pick<
	AddModelPageViewProps,
	| "providerStates"
	| "duplicateSourceModel"
	| "currentDefaultModel"
	| "isSaving"
	| "onProviderChange"
	| "onCreateModel"
	| "aiModelCreation"
> & {
	selectedProviderState: ProviderState;
};

/** Picks the AI Governance create form, or the Coder Agents form when duplicating or not permitted. */
const AddModelForm: React.FC<AddModelFormProps> = ({
	providerStates,
	selectedProviderState,
	duplicateSourceModel,
	currentDefaultModel,
	isSaving,
	onProviderChange,
	onCreateModel,
	aiModelCreation,
}) => {
	const { organization } = useOrganizationModels();
	if (
		aiModelCreation &&
		!(duplicateSourceModel && aiModelCreation.canAddConfigurations)
	) {
		// Permissions differ per organization, so a switch starts a new form
		// instead of keeping values that the new organization hides.
		return (
			<CreateModelForm
				key={organization.id}
				providerStates={providerStates}
				selectedProviderState={selectedProviderState}
				onProviderChange={onProviderChange}
				chatModels={aiModelCreation.chatModels}
				canAddConfigurations={aiModelCreation.canAddConfigurations}
				canSetPrice={aiModelCreation.canSetPrice}
				isSaving={isSaving}
				onCreate={aiModelCreation.onCreate}
			/>
		);
	}
	return (
		<ModelForm
			duplicateSourceModel={duplicateSourceModel}
			currentDefaultModel={currentDefaultModel}
			providerStates={providerStates}
			selectedProviderState={selectedProviderState}
			onProviderChange={onProviderChange}
			isSaving={isSaving}
			isDeleting={false}
			onCreateModel={onCreateModel}
			onUpdateModel={async () => {}}
		/>
	);
};

const AddModelPageView: React.FC<AddModelPageViewProps> = ({
	isLoading,
	loadError,
	refetchError,
	selectedProviderState,
	...formProps
}) => {
	const {
		organization,
		accessibleOrganizations,
		permissionsByOrganization,
		aiGovernanceEnabled,
	} = useOrganizationModels();
	const location = useLocation();
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const creatableOrganizations = creatableModelOrganizations(
		accessibleOrganizations,
		permissionsByOrganization,
		aiGovernanceEnabled,
	);
	const organizationPicker = creatableOrganizations.length > 1 && (
		<OrganizationField
			id="add-model-organization"
			organization={organization}
			organizations={creatableOrganizations}
			labelOrganizations={accessibleOrganizations}
			className="w-60"
			optionsTabbable
			onChange={(nextOrganization) => {
				void navigate(
					selectModelOrganizationPath(
						location.pathname,
						nextOrganization,
						searchParams,
					),
				);
			}}
		/>
	);

	if (isLoading) {
		return <Loader fullscreen />;
	}

	if (loadError) {
		return (
			<div className="flex flex-col items-start gap-4">
				<ModelFormBackLink />
				<ErrorAlert error={loadError} />
				{organizationPicker}
			</div>
		);
	}

	if (!selectedProviderState) {
		return (
			<div className="flex flex-col items-start gap-4">
				<ModelFormBackLink />
				<Alert severity="warning">
					<AlertTitle>Provider not found</AlertTitle>
					<AlertDescription>
						The provider you are trying to add a model for is not available.
						Please try again.
					</AlertDescription>
				</Alert>
				{organizationPicker}
			</div>
		);
	}

	return (
		<div className="flex flex-col gap-4">
			{Boolean(refetchError) && <ErrorAlert error={refetchError} />}
			<AddModelForm
				selectedProviderState={selectedProviderState}
				{...formProps}
			/>
		</div>
	);
};

export default AddModelPageView;
