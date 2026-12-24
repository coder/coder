import type { FormikContextType } from "formik";
import {
	Link as RouterLink,
	useLocation,
	useNavigate,
	useSearchParams,
} from "react-router";
import type * as TypesGen from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { Link } from "#/components/Link/Link";
import { OrganizationField } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { Spinner } from "#/components/Spinner/Spinner";
import { PricingEstimateFields } from "#/modules/aiModels/ModelConfigFields";
import { ModelIdentifierField } from "#/modules/aiModels/ModelIdentifierField";
import type {
	ModelConfigFormBuildResult,
	ModelFormValues,
} from "#/modules/aiModels/modelConfigFormLogic";
import type { ProviderState } from "#/modules/aiModels/providerStates";
import { docs } from "#/utils/docs";
import type { FormHelpers } from "#/utils/formUtils";
import {
	creatableModelOrganizations,
	selectModelOrganizationPath,
	useOrganizationModels,
	useOrganizationModelsPath,
} from "../organizationModels";
import {
	CollapsibleSection,
	ConfigurationTuningSections,
	ContextLimitField,
	DisplayNameField,
} from "./CoderAgentsConfigurationFields";
import { ModelFormProviderSelect } from "./ModelFormProviderSelect";

/**
 * Read-only when editing. When adding, a picker of the organizations where
 * the user can create models, hidden when there is only one.
 */
export const ModelFormOrganizationField: React.FC<{
	isEditing: boolean;
	className?: string;
	/**
	 * The organizations to offer. Defaults to those where the user can add a
	 * model with either form.
	 */
	creatableOrganizations?: readonly TypesGen.Organization[];
}> = ({ isEditing, className, creatableOrganizations: offered }) => {
	const {
		organization,
		accessibleOrganizations,
		permissionsByOrganization,
		aiGovernanceEnabled,
	} = useOrganizationModels();
	const location = useLocation();
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();

	if (isEditing) {
		return (
			<OrganizationField
				id="model-form-organization"
				organization={organization}
				organizations={accessibleOrganizations}
				readOnly
			/>
		);
	}
	const creatableOrganizations =
		offered ??
		creatableModelOrganizations(
			accessibleOrganizations,
			permissionsByOrganization,
			aiGovernanceEnabled,
		);
	if (creatableOrganizations.length <= 1) {
		return null;
	}
	return (
		<OrganizationField
			id="model-form-organization"
			className={className}
			organization={organization}
			organizations={creatableOrganizations}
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
};

const submitLabels = {
	add: "Add model",
	edit: "Update model",
	duplicate: "Create duplicate",
} as const;

export const ModelFormFields: React.FC<{
	form: FormikContextType<ModelFormValues>;
	mode: "add" | "edit" | "duplicate";
	providerStates: readonly ProviderState[];
	selectedProviderState: ProviderState;
	selectedProviderKey: string;
	selectedProviderType: string;
	onProviderChange: (providerKey: string) => void;
	isDuplicating: boolean;
	isEditing: boolean;
	isSaving: boolean;
	isReadOnly: boolean;
	canSubmit: boolean;
	initialModel?: TypesGen.ChatModel;
	modelField: FormHelpers;
	contextLimitField: FormHelpers;
	compressionThresholdField: FormHelpers;
	displayNameField: FormHelpers;
	setDefaultDisabled: boolean;
	modelConfigFormBuildResult: ModelConfigFormBuildResult;
	showCostEstimate: boolean;
	setShowCostEstimate: (open: boolean) => void;
	showProviderConfig: boolean;
	setShowProviderConfig: (open: boolean) => void;
	showAdvanced: boolean;
	setShowAdvanced: (open: boolean) => void;
}> = ({
	form,
	mode,
	providerStates,
	selectedProviderState,
	selectedProviderKey,
	selectedProviderType,
	onProviderChange,
	isDuplicating,
	isEditing,
	isSaving,
	isReadOnly,
	canSubmit,
	initialModel,
	modelField,
	contextLimitField,
	compressionThresholdField,
	displayNameField,
	setDefaultDisabled,
	modelConfigFormBuildResult,
	showCostEstimate,
	setShowCostEstimate,
	showProviderConfig,
	setShowProviderConfig,
	showAdvanced,
	setShowAdvanced,
}) => {
	const modelsPath = useOrganizationModelsPath();
	const fieldsDisabled = isSaving || isReadOnly;

	return (
		<div className="border p-6 rounded-lg">
			<form
				onSubmit={form.handleSubmit}
				spellCheck={false}
				autoComplete="off"
				className="flex flex-col gap-6"
			>
				<div className="grid items-start gap-4 sm:grid-cols-2">
					<ModelFormProviderSelect
						providerStates={providerStates}
						selectedProviderKey={selectedProviderKey}
						isEditing={mode === "edit"}
						onProviderChange={onProviderChange}
						disabled={
							isDuplicating || isReadOnly || providerStates.length === 0
						}
					/>
					<div className="flex flex-col gap-1">
						<ModelIdentifierField
							form={form}
							knownModelDefaultsForm={form}
							modelField={modelField}
							mode={mode}
							selectedProvider={selectedProviderType}
							disabled={fieldsDisabled}
							controlClassName="shadow-none"
						/>
						<label
							htmlFor="isDefault"
							className="flex w-fit cursor-pointer items-center gap-2 font-normal text-sm leading-6 text-content-secondary"
						>
							<Checkbox
								id="isDefault"
								checked={form.values.isDefault}
								onCheckedChange={(checked) =>
									form.setFieldValue("isDefault", checked === true)
								}
								disabled={setDefaultDisabled || isReadOnly}
							/>
							Set as Coder Agents default model
						</label>
					</div>
					<DisplayNameField
						field={displayNameField}
						disabled={fieldsDisabled}
						placeholder={initialModel?.model ?? "Model name"}
						markRequired
					/>
					<ContextLimitField
						field={contextLimitField}
						disabled={fieldsDisabled}
					/>
					<ModelFormOrganizationField isEditing={isEditing} />
				</div>

				<div className="rounded-lg border">
					<CollapsibleSection
						title="Cost estimate"
						description={
							<>
								Estimated price per million tokens in USD. Prices are read-only.{" "}
								Model prices are managed by AI Gateway.{" "}
								<Link
									href={docs(
										"/ai-governance/control/cost-controls#configure-model-prices",
									)}
									size="sm"
									target="_blank"
									rel="noreferrer"
								>
									Learn how to configure model prices.
								</Link>
							</>
						}
						open={showCostEstimate}
						onOpenChange={setShowCostEstimate}
						contentClassName="grid grid-cols-2 gap-3 pt-3 pl-6 md:grid-cols-4"
					>
						<PricingEstimateFields
							provider={selectedProviderType}
							model={form.values.model}
						/>
					</CollapsibleSection>

					<ConfigurationTuningSections
						provider={selectedProviderState.provider}
						form={form}
						fieldErrors={modelConfigFormBuildResult.fieldErrors}
						disabled={fieldsDisabled}
						compressionThresholdField={compressionThresholdField}
						showProviderConfig={showProviderConfig}
						setShowProviderConfig={setShowProviderConfig}
						showAdvanced={showAdvanced}
						setShowAdvanced={setShowAdvanced}
					/>
				</div>

				<div className="flex items-center justify-end gap-3">
					<RouterLink to={modelsPath}>
						<Button variant="outline" type="button">
							Cancel
						</Button>
					</RouterLink>
					{!isReadOnly && (
						<Button type="submit" disabled={!canSubmit}>
							{isSaving && <Spinner loading />}
							{submitLabels[mode]}
						</Button>
					)}
				</div>
			</form>
		</div>
	);
};
