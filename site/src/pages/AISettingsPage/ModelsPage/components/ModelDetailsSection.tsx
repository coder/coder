import type { FormikContextType } from "formik";
import { Link as RouterLink } from "react-router";
import { FormField } from "#/components/FormField/FormField";
import { Link } from "#/components/Link/Link";
import { ModelIdentifierField } from "#/modules/aiModels/ModelIdentifierField";
import type { ProviderState } from "#/modules/aiModels/providerStates";
import { getFormHelpers } from "#/utils/formUtils";
import type { CreateModelFormValues } from "./createModelFormLogic";
import { ModelFormOrganizationField } from "./ModelFormFields";
import { ModelFormProviderSelect } from "./ModelFormProviderSelect";

/** Says the organization already has the model, and where to view it. */
export type ExistingModelNotice = { message: string; href: string };

/** The organization, provider, identifier and display name of a new model. */
export const ModelDetailsSection: React.FC<{
	form: FormikContextType<CreateModelFormValues>;
	providerStates: readonly ProviderState[];
	selectedProviderState: ProviderState;
	onProviderChange: (providerKey: string) => void;
	existingModelNotice?: ExistingModelNotice;
	disabled: boolean;
}> = ({
	form,
	providerStates,
	selectedProviderState,
	onProviderChange,
	existingModelNotice,
	disabled,
}) => {
	const getFieldHelpers = getFormHelpers(form);
	return (
		<section className="flex flex-col gap-4">
			<h2 className="m-0 text-base font-medium text-content-primary">
				Model details
			</h2>
			<div className="grid items-start gap-4 sm:grid-cols-2">
				<ModelFormOrganizationField isEditing={false} className="w-full" />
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
						form={form}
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
				<FormField
					field={getFieldHelpers("displayName")}
					label="Display name"
					description="Friendly name. Defaults to identifier if blank."
					descriptionPosition="below"
					placeholder="Model name"
					disabled={disabled}
				/>
			</div>
		</section>
	);
};
