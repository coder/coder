import { cn } from "cn";
import type { FormikContextType } from "formik";
import { ChevronDownIcon, ChevronRightIcon } from "lucide-react";
import {
	Link as RouterLink,
	useLocation,
	useNavigate,
	useSearchParams,
} from "react-router";
import { getVisibleProviderFields } from "#/api/chatModelOptions";
import type * as TypesGen from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import { Input } from "#/components/Input/Input";
import { Label } from "#/components/Label/Label";
import { Link } from "#/components/Link/Link";
import { OrganizationField } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	GeneralModelConfigFields,
	ModelConfigFields,
	PricingEstimateFields,
	ReasoningEffortConfigFields,
} from "#/modules/aiModels/ModelConfigFields";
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
	CompressionThresholdField,
	ContextLimitField,
} from "./CoderAgentsConfigurationFields";
import { ModelFormProviderSelect } from "./ModelFormProviderSelect";

/** A titled section of the model form that expands and collapses. */
export const CollapsibleSection: React.FC<{
	title: string;
	description: React.ReactNode;
	open: boolean;
	onOpenChange: (open: boolean) => void;
	className?: string;
	contentClassName?: string;
	children: React.ReactNode;
}> = ({
	title,
	description,
	open,
	onOpenChange,
	className,
	contentClassName,
	children,
}) => {
	return (
		<Collapsible
			open={open}
			onOpenChange={onOpenChange}
			className={cn("p-4", className)}
		>
			<CollapsibleTrigger className="flex w-full cursor-pointer items-start gap-2 bg-transparent p-0 text-left transition-colors hover:text-content-primary">
				{open ? (
					<ChevronDownIcon className="mt-1 size-4 shrink-0 text-content-secondary" />
				) : (
					<ChevronRightIcon className="mt-1 size-4 shrink-0 text-content-secondary" />
				)}
				<div>
					<h3 className="m-0 text-sm text-content-primary">{title}</h3>
					<p className="m-0 text-xs text-content-secondary">{description}</p>
				</div>
			</CollapsibleTrigger>
			<CollapsibleContent>
				<div className={contentClassName}>{children}</div>
			</CollapsibleContent>
		</Collapsible>
	);
};

/**
 * Read-only when editing. When adding, a picker of the organizations where
 * the user can create models, hidden when there is only one.
 */
export const ModelFormOrganizationField: React.FC<{
	isEditing: boolean;
	className?: string;
}> = ({ isEditing, className }) => {
	const { organization, accessibleOrganizations, permissionsByOrganization } =
		useOrganizationModels();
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
	const creatableOrganizations = creatableModelOrganizations(
		accessibleOrganizations,
		permissionsByOrganization,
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
	const hasProviderConfigFields =
		getVisibleProviderFields(selectedProviderState.provider).length > 0;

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
					<div className="grid gap-1.5">
						<Label
							htmlFor={displayNameField.id}
							className="flex items-center gap-1 leading-6 text-content-primary"
						>
							Display name{" "}
							<span className="text-xs font-bold text-content-destructive">
								*
							</span>
						</Label>
						<p className="m-0 text-xs text-content-secondary">
							Friendly name. Defaults to identifier if blank.
						</p>
						<Input
							id={displayNameField.id}
							name={displayNameField.name}
							className="placeholder:text-content-disabled shadow-none"
							placeholder={initialModel?.model ?? "Model name"}
							value={displayNameField.value}
							onChange={displayNameField.onChange}
							onBlur={displayNameField.onBlur}
							disabled={fieldsDisabled}
						/>
					</div>
					<ContextLimitField
						field={contextLimitField}
						disabled={fieldsDisabled}
					/>
					<ModelFormOrganizationField isEditing={isEditing} />
				</div>

				<div className="overflow-hidden rounded-lg border">
					<CollapsibleSection
						title="Cost estimate"
						description={
							<>
								Estimated price per million tokens in USD. Prices are read-only.{" "}
								Model prices are managed by AI Gateway.{" "}
								<Link
									href={docs(
										"/ai-governance/ai-gateway/cost-controls#configure-model-prices",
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

					{hasProviderConfigFields && (
						<CollapsibleSection
							title="Provider configuration"
							description="Tune provider-specific behavior like reasoning, tool calling, and web search."
							open={showProviderConfig}
							onOpenChange={setShowProviderConfig}
							className="border-t"
							contentClassName="pt-3 pl-6"
						>
							<ModelConfigFields
								provider={selectedProviderState.provider}
								form={form}
								fieldErrors={modelConfigFormBuildResult.fieldErrors}
								disabled={fieldsDisabled}
							>
								<ReasoningEffortConfigFields
									provider={selectedProviderState.provider}
									form={form}
									fieldErrors={modelConfigFormBuildResult.fieldErrors}
									disabled={fieldsDisabled}
								/>
							</ModelConfigFields>
						</CollapsibleSection>
					)}

					<CollapsibleSection
						title="Advanced"
						description="Low-level parameters like temperature and penalties. Rarely need changing."
						open={showAdvanced}
						onOpenChange={setShowAdvanced}
						className="border-t"
						contentClassName="grid grid-cols-2 gap-3 pt-3 pl-6 sm:grid-cols-3"
					>
						<GeneralModelConfigFields
							provider={selectedProviderState.provider}
							form={form}
							fieldErrors={modelConfigFormBuildResult.fieldErrors}
							disabled={fieldsDisabled}
						/>
						<CompressionThresholdField
							field={compressionThresholdField}
							disabled={fieldsDisabled}
						/>
					</CollapsibleSection>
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
