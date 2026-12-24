import type { FormikContextType } from "formik";
import { Link as RouterLink } from "react-router";
import { Input } from "#/components/Input/Input";
import { Label } from "#/components/Label/Label";
import { Link } from "#/components/Link/Link";
import { ModelIdentifierField } from "#/modules/aiModels/ModelIdentifierField";
import type { ProviderState } from "#/modules/aiModels/providerStates";
import type {
	KnownModelDefaultsForm,
	ModelIdentifierForm,
} from "#/modules/aiModels/useKnownModelSearch";
import { getFormHelpers } from "#/utils/formUtils";
import {
	aiModelCreatorOrganizations,
	useOrganizationModels,
} from "../organizationModels";
import type { CreateModelFormValues } from "./createModelFormLogic";
import { ModelFormOrganizationField } from "./ModelFormFields";
import { ModelFormProviderSelect } from "./ModelFormProviderSelect";

/** Says the organization already has the model, and where to view it. */
export type ExistingModelNotice = { message: string; href: string };

/** The organization, provider, identifier and display name of a new model. */
export const CreateModelDetailsFields: React.FC<{
	form: FormikContextType<CreateModelFormValues>;
	providerStates: readonly ProviderState[];
	selectedProviderState: ProviderState;
	onProviderChange: (providerKey: string) => void;
	/** The form the identifier field commits through. */
	identifierForm: ModelIdentifierForm;
	knownModelDefaultsForm: KnownModelDefaultsForm;
	existingModelNotice?: ExistingModelNotice;
	disabled: boolean;
}> = ({
	form,
	providerStates,
	selectedProviderState,
	onProviderChange,
	identifierForm,
	knownModelDefaultsForm,
	existingModelNotice,
	disabled,
}) => {
	const getFieldHelpers = getFormHelpers(form);
	const {
		accessibleOrganizations,
		permissionsByOrganization,
		aiGovernanceEnabled,
	} = useOrganizationModels();
	const displayNameField = getFieldHelpers("displayName");
	const displayNameDescriptionId = `${displayNameField.id}-description`;
	return (
		<section className="flex flex-col gap-4">
			<h2 className="m-0 text-base font-medium text-content-primary">
				Model details
			</h2>
			<div className="grid items-start gap-4 sm:grid-cols-2">
				<ModelFormOrganizationField
					isEditing={false}
					className="w-full"
					// This form saves only where the user can create AI Governance
					// models, so it doesn't offer the other organizations.
					creatableOrganizations={aiModelCreatorOrganizations(
						accessibleOrganizations,
						permissionsByOrganization,
						Boolean(aiGovernanceEnabled),
					)}
				/>
				<ModelFormProviderSelect
					providerStates={providerStates}
					selectedProviderKey={selectedProviderState.key}
					onProviderChange={onProviderChange}
					disabled={disabled || providerStates.length === 0}
					isEditing={false}
					showProviderType={false}
					descriptionPosition="below"
				/>
				<div className="flex flex-col gap-1">
					<ModelIdentifierField
						form={identifierForm}
						knownModelDefaultsForm={knownModelDefaultsForm}
						modelField={getFieldHelpers("model")}
						mode="add"
						selectedProvider={selectedProviderState.provider}
						disabled={disabled}
						controlClassName="shadow-none"
						descriptionPosition="below"
					/>
					{existingModelNotice && (
						<p role="alert" className="m-0 text-xs text-content-destructive">
							{existingModelNotice.message}{" "}
							<Link asChild size="sm">
								<RouterLink to={existingModelNotice.href}>
									View model
								</RouterLink>
							</Link>
						</p>
					)}
				</div>
				{/* Matches the label and spacing of the other model detail fields. */}
				<div className="grid gap-1.5">
					<Label
						htmlFor={displayNameField.id}
						className="leading-6 text-content-primary"
					>
						Display name
					</Label>
					<Input
						id={displayNameField.id}
						name={displayNameField.name}
						value={displayNameField.value}
						onChange={displayNameField.onChange}
						onBlur={displayNameField.onBlur}
						placeholder="Model name"
						disabled={disabled}
						aria-describedby={displayNameDescriptionId}
					/>
					<p
						id={displayNameDescriptionId}
						className="m-0 text-xs text-content-secondary"
					>
						Friendly name. Defaults to identifier if blank.
					</p>
				</div>
			</div>
		</section>
	);
};
