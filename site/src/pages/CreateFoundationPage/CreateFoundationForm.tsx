import { useFormik } from "formik";
import { useId } from "react";
import { isApiValidationError } from "#/api/errors";
import type {
	CreateFoundationRequest,
	Organization,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { FileUpload } from "#/components/FileUpload/FileUpload";
import {
	FormFields,
	FormFooter,
	FormSection,
	HorizontalForm,
} from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { OrganizationAutocomplete } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	FoundationSettingsFields,
	type FoundationSettingsValues,
	foundationSettingsValidationSchema,
} from "#/modules/foundations/FoundationSettingsFields";

const initialValues: FoundationSettingsValues = {
	name: "",
	display_name: "",
	description: "",
	icon: "",
	provisioner_tags: {},
	prevent_destroy_with_workspaces: true,
};

type CreateFoundationFormProps = {
	showOrganizationPicker: boolean;
	organizations: readonly Organization[];
	organization: Organization | null;
	onOrganizationChange: (organization: Organization | null) => void;
	/**
	 * Whether the user may apply foundations in the selected organization, or
	 * undefined while the permission check loads.
	 */
	canApply: boolean | undefined;
	upload: {
		file: File | undefined;
		isUploading: boolean;
		onUpload: (file: File) => void;
		onRemove: () => void;
	};
	isSubmitting: boolean;
	error: unknown;
	onSubmit: (
		request: CreateFoundationRequest,
		organization: Organization,
	) => void;
	onCancel: () => void;
};

/**
 * The form for a new foundation, with an optional archive that becomes its
 * first version.
 */
export const CreateFoundationForm: React.FC<CreateFoundationFormProps> = ({
	showOrganizationPicker,
	organizations,
	organization,
	onOrganizationChange,
	canApply,
	upload,
	isSubmitting,
	error,
	onSubmit,
	onCancel,
}) => {
	const organizationFieldId = useId();
	const form = useFormik<FoundationSettingsValues>({
		initialValues,
		validationSchema: foundationSettingsValidationSchema,
		onSubmit: (values) => {
			if (!organization) {
				return;
			}
			onSubmit(
				{
					...values,
					// The server rejects turning protection off without apply
					// permission, which is still loading or missing here.
					prevent_destroy_with_workspaces:
						values.prevent_destroy_with_workspaces || canApply !== true,
				},
				organization,
			);
		},
	});
	const showOrganizationError = form.submitCount > 0 && !organization;

	return (
		<HorizontalForm
			onSubmit={form.handleSubmit}
			aria-label="Create foundation form"
			className="pb-12"
		>
			{Boolean(error) && !isApiValidationError(error) && (
				<ErrorAlert error={error} />
			)}

			<FoundationSettingsFields
				form={form}
				error={error}
				isSubmitting={isSubmitting}
				canApply={canApply}
				generalFieldsStart={
					showOrganizationPicker && (
						<FormField
							id={organizationFieldId}
							label="Organization"
							required
							field={{
								name: "organization",
								id: organizationFieldId,
								value: organization?.name,
								// The picker reports changes through its own onChange.
								onChange: () => {},
								onBlur: () => {},
								error: showOrganizationError,
								helperText: showOrganizationError
									? "Please select an organization."
									: undefined,
							}}
							control={(props) => (
								<OrganizationAutocomplete
									{...props}
									required
									value={organization}
									options={organizations}
									onChange={(newOrganization) => {
										onOrganizationChange(newOrganization);
										// Apply permission is per organization, so go back to
										// the protected default.
										void form.setFieldValue(
											"prevent_destroy_with_workspaces",
											true,
										);
									}}
									disabled={isSubmitting}
								/>
							)}
						/>
					)
				}
			/>

			<FormSection
				title="Terraform files"
				description="Optionally upload the Terraform files to save them as the foundation's first version."
			>
				<FormFields>
					<FileUpload
						isUploading={upload.isUploading}
						onUpload={upload.onUpload}
						onRemove={upload.onRemove}
						file={upload.file}
						removeLabel="Remove file"
						title="Upload Terraform files"
						description="A .tar or .zip archive of the foundation's Terraform files."
						extensions={["tar", "zip"]}
					/>
				</FormFields>
			</FormSection>

			<FormFooter>
				<Button variant="outline" onClick={onCancel}>
					Cancel
				</Button>
				<Button type="submit" disabled={isSubmitting || upload.isUploading}>
					<Spinner loading={isSubmitting} />
					Create foundation
				</Button>
			</FormFooter>
		</HorizontalForm>
	);
};
