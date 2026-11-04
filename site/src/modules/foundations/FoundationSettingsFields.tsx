import { cn } from "cn";
import type { FormikContextType } from "formik";
import * as Yup from "yup";
import type { UpdateFoundationRequest } from "#/api/typesGenerated";
import { FormFields, FormSection } from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { IconField } from "#/components/IconField/IconField";
import { Textarea } from "#/components/Textarea/Textarea";
import { ProvisionerTagsField } from "#/modules/provisioners/ProvisionerTagsField";
import {
	displayNameValidator,
	getFormHelpers,
	iconValidator,
	nameValidator,
	onChangeTrimmed,
} from "#/utils/formUtils";
import { DestroyProtectionField } from "./DestroyProtectionField";

/** The server requires fewer than 128 characters. */
const MAX_DESCRIPTION_LENGTH = 127;

export type FoundationSettingsValues = Required<UpdateFoundationRequest>;

/** Foundations follow the same naming rules as templates. */
export const foundationSettingsValidationSchema = Yup.object({
	name: nameValidator("Name"),
	display_name: displayNameValidator("Display name"),
	description: Yup.string().max(
		MAX_DESCRIPTION_LENGTH,
		`Please enter a description that is no longer than ${MAX_DESCRIPTION_LENGTH} characters.`,
	),
	icon: iconValidator,
});

type FoundationSettingsFieldsProps = {
	form: FormikContextType<FoundationSettingsValues>;
	error: unknown;
	isSubmitting: boolean;
	/**
	 * Whether the user may change destroy protection, or undefined while the
	 * permission check loads.
	 */
	canApply: boolean | undefined;
	/** Rendered above the name, for example an organization picker. */
	generalFieldsStart?: React.ReactNode;
};

/**
 * Renders the General, Display, and Provisioning sections of a foundation
 * form, with generalFieldsStart first in General.
 */
export const FoundationSettingsFields: React.FC<
	FoundationSettingsFieldsProps
> = ({ form, error, isSubmitting, canApply, generalFieldsStart }) => {
	const getFieldHelpers = getFormHelpers(form, error);
	const descriptionField = getFieldHelpers("description", {
		maxLength: MAX_DESCRIPTION_LENGTH,
	});

	return (
		<>
			<FormSection
				title="General"
				description="The name identifies the foundation in URLs, the CLI, and the coder_foundation data source."
			>
				<FormFields>
					{generalFieldsStart}
					<FormField
						field={getFieldHelpers("name")}
						label="Name"
						disabled={isSubmitting}
						onChange={onChangeTrimmed(form)}
						required
					/>
				</FormFields>
			</FormSection>

			<FormSection
				title="Display"
				description="A friendly name, description, and icon to help template authors identify the foundation."
			>
				<FormFields>
					<FormField
						field={getFieldHelpers("display_name")}
						label="Display name"
						disabled={isSubmitting}
					/>
					<FormField
						field={descriptionField}
						label="Description"
						control={(props) => (
							<Textarea
								{...props}
								{...form.getFieldProps("description")}
								disabled={isSubmitting}
								rows={3}
								className={cn(
									descriptionField.error && "border-border-destructive",
								)}
							/>
						)}
					/>
					<IconField
						{...getFieldHelpers("icon")}
						disabled={isSubmitting}
						onChange={onChangeTrimmed(form)}
						onPickEmoji={(value) => form.setFieldValue("icon", value)}
					/>
				</FormFields>
			</FormSection>

			<FormSection
				title="Provisioning"
				description="Tags route this foundation's builds to provisioner daemons. Use a dedicated pool started with --job-types=foundation_build so template code never runs with the foundation's credentials."
			>
				<FormFields>
					<ProvisionerTagsField
						value={form.values.provisioner_tags}
						onChange={(tags) => form.setFieldValue("provisioner_tags", tags)}
					/>
					<DestroyProtectionField
						checked={form.values.prevent_destroy_with_workspaces}
						onCheckedChange={(checked) =>
							form.setFieldValue("prevent_destroy_with_workspaces", checked)
						}
						canApply={canApply !== false}
						disabled={isSubmitting || canApply === undefined}
					/>
				</FormFields>
			</FormSection>
		</>
	);
};
