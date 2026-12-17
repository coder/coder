import { useFormik } from "formik";
import { useState } from "react";
import * as Yup from "yup";
import { isApiValidationError } from "#/api/errors";
import type {
	CreateFoundationRequest,
	Organization,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import {
	FormFields,
	FormFooter,
	FormSection,
	HorizontalForm,
} from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { OrganizationAutocomplete } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { Spinner } from "#/components/Spinner/Spinner";
import { FoundationDisplaySection } from "#/modules/foundations/FoundationDisplaySection";
import { FoundationProvisionerTagsSection } from "#/modules/foundations/FoundationProvisionerTagsSection";
import {
	foundationDescriptionMaxLength,
	foundationFieldsSchema,
} from "#/modules/foundations/foundationForm";
import { getFormHelpers, onChangeTrimmed } from "#/utils/formUtils";

type CreateFoundationFormValues = Required<CreateFoundationRequest> & {
	organization: string;
};

const validationSchema = Yup.object({
	organization: Yup.string().required("Please select an organization."),
	...foundationFieldsSchema,
});

type CreateFoundationFormProps = {
	/**
	 * The organizations where the user may create a foundation. One of them
	 * is selected at the start when it is the only one.
	 */
	organizations: readonly Organization[];
	showOrganizations: boolean;
	error: unknown;
	isSubmitting: boolean;
	onSubmit: (organization: string, request: CreateFoundationRequest) => void;
	onCancel: () => void;
};

/** The form that creates a foundation. */
export const CreateFoundationForm: React.FC<CreateFoundationFormProps> = ({
	organizations,
	showOrganizations,
	error,
	isSubmitting,
	onSubmit,
	onCancel,
}) => {
	const [submittedName, setSubmittedName] = useState<string>();
	const form = useFormik<CreateFoundationFormValues>({
		initialValues: {
			organization: organizations.length === 1 ? organizations[0].name : "",
			name: "",
			display_name: "",
			description: "",
			icon: "",
			provisioner_tags: {},
		},
		validationSchema,
		onSubmit: (values) => {
			setSubmittedName(values.name);
			onSubmit(values.organization, {
				name: values.name,
				...(values.display_name ? { display_name: values.display_name } : {}),
				...(values.description ? { description: values.description } : {}),
				...(values.icon ? { icon: values.icon } : {}),
				...(Object.keys(values.provisioner_tags).length > 0
					? { provisioner_tags: values.provisioner_tags }
					: {}),
			});
		},
	});
	const getFieldHelpers = getFormHelpers<CreateFoundationFormValues>(
		form,
		error,
	);
	// The API's error on the name holds for the name that was sent only.
	const nameField = getFormHelpers<CreateFoundationFormValues>(
		form,
		form.values.name === submittedName ? error : undefined,
	)("name");
	const descriptionField = getFieldHelpers("description", {
		maxLength: foundationDescriptionMaxLength,
	});
	const selectedOrganization =
		organizations.find((org) => org.name === form.values.organization) ?? null;

	return (
		<HorizontalForm onSubmit={form.handleSubmit} className="pb-12">
			{Boolean(error) && !isApiValidationError(error) && (
				<ErrorAlert error={error} />
			)}

			<FormSection
				title="General"
				description="The name identifies the foundation in URLs and the API."
			>
				<FormFields>
					{showOrganizations && (
						<FormField
							field={getFieldHelpers("organization")}
							label="Organization"
							required
							control={(controlProps) => (
								<OrganizationAutocomplete
									{...controlProps}
									required
									value={selectedOrganization}
									options={organizations}
									onChange={(organization) =>
										form.setFieldValue("organization", organization?.name ?? "")
									}
								/>
							)}
						/>
					)}

					<FormField
						field={nameField}
						label="Name"
						disabled={isSubmitting}
						onChange={onChangeTrimmed(form)}
						required
						className="w-full"
					/>
				</FormFields>
			</FormSection>

			<FoundationDisplaySection
				displayNameField={getFieldHelpers("display_name")}
				descriptionField={descriptionField}
				iconField={getFieldHelpers("icon")}
				disabled={isSubmitting}
				onIconChange={onChangeTrimmed(form)}
				onPickEmoji={(value) => form.setFieldValue("icon", value)}
			/>

			<FoundationProvisionerTagsSection
				value={form.values.provisioner_tags}
				onChange={(tags) => form.setFieldValue("provisioner_tags", tags)}
				field={getFieldHelpers("provisioner_tags")}
			/>

			<FormFooter>
				<Button onClick={onCancel} variant="outline" type="button">
					Cancel
				</Button>
				<Button type="submit" disabled={isSubmitting}>
					<Spinner loading={isSubmitting} />
					Create foundation
				</Button>
			</FormFooter>
		</HorizontalForm>
	);
};
