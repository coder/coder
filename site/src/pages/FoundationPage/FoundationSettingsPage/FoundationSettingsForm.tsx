import { useFormik } from "formik";
import isEqual from "lodash/isEqual";
import { useEffect, useId, useRef } from "react";
import * as Yup from "yup";
import { isApiValidationError } from "#/api/errors";
import type { Foundation, UpdateFoundationRequest } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import {
	FormFields,
	FormFooter,
	FormSection,
	HorizontalForm,
} from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { Label } from "#/components/Label/Label";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	StackLabel,
	StackLabelHelperText,
} from "#/components/StackLabel/StackLabel";
import { Switch } from "#/components/Switch/Switch";
import { FoundationDisplaySection } from "#/modules/foundations/FoundationDisplaySection";
import { FoundationProvisionerTagsSection } from "#/modules/foundations/FoundationProvisionerTagsSection";
import {
	foundationDescriptionMaxLength,
	foundationFieldsSchema,
} from "#/modules/foundations/foundationForm";
import { getFormHelpers, onChangeTrimmed } from "#/utils/formUtils";

type FoundationSettingsFormValues = Required<UpdateFoundationRequest>;

const validationSchema = Yup.object(foundationFieldsSchema);

const formValues = (foundation: Foundation): FoundationSettingsFormValues => ({
	name: foundation.name,
	display_name: foundation.display_name,
	description: foundation.description,
	icon: foundation.icon,
	provisioner_tags: foundation.provisioner_tags,
	prevent_destroy_with_workspaces: foundation.prevent_destroy_with_workspaces,
});

type FoundationSettingsFormProps = {
	foundation: Foundation;
	canChangeDestroyProtection: boolean;
	error: unknown;
	/**
	 * Receives the fields that differ from the values the form started with,
	 * and returns the saved foundation, or rejects when the save fails.
	 */
	onSubmit: (request: UpdateFoundationRequest) => Promise<Foundation>;
};

/**
 * The form of a foundation's settings, destroy protection included. A new read
 * of the foundation replaces the values while there are no edits.
 */
export const FoundationSettingsForm: React.FC<FoundationSettingsFormProps> = ({
	foundation,
	canChangeDestroyProtection,
	error,
	onSubmit,
}) => {
	const destroyProtectionId = useId();
	const form = useFormik<FoundationSettingsFormValues>({
		initialValues: formValues(foundation),
		validationSchema,
		onSubmit: async (values, { resetForm }) => {
			const initial = form.initialValues;
			const saved = await onSubmit({
				...(values.name !== initial.name ? { name: values.name } : {}),
				...(values.display_name !== initial.display_name
					? { display_name: values.display_name }
					: {}),
				...(values.description !== initial.description
					? { description: values.description }
					: {}),
				...(values.icon !== initial.icon ? { icon: values.icon } : {}),
				...(!isEqual(values.provisioner_tags, initial.provisioner_tags)
					? { provisioner_tags: values.provisioner_tags }
					: {}),
				...(values.prevent_destroy_with_workspaces !==
				initial.prevent_destroy_with_workspaces
					? {
							prevent_destroy_with_workspaces:
								values.prevent_destroy_with_workspaces,
						}
					: {}),
			}).catch(() => undefined);
			// The page shows a failed save through `error`.
			if (saved) {
				resetForm({ values: formValues(saved) });
			}
		},
	});
	const { dirty, resetForm } = form;
	const seededFrom = useRef(foundation);
	// Formik resets only imperatively, so the re-seed runs in an effect.
	useEffect(() => {
		if (dirty || foundation === seededFrom.current) {
			return;
		}
		seededFrom.current = foundation;
		resetForm({ values: formValues(foundation) });
	}, [dirty, foundation, resetForm]);
	const getFieldHelpers = getFormHelpers<FoundationSettingsFormValues>(
		form,
		error,
	);
	const descriptionField = getFieldHelpers("description", {
		maxLength: foundationDescriptionMaxLength,
	});

	return (
		<HorizontalForm onSubmit={form.handleSubmit}>
			{Boolean(error) && !isApiValidationError(error) && (
				<ErrorAlert error={error} />
			)}

			<FormSection
				title="General"
				description="The name identifies the foundation in URLs and the API."
			>
				<FormFields>
					<FormField
						field={getFieldHelpers("name")}
						label="Name"
						disabled={form.isSubmitting}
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
				disabled={form.isSubmitting}
				onIconChange={onChangeTrimmed(form)}
				onPickEmoji={(value) => form.setFieldValue("icon", value)}
			/>

			<FoundationProvisionerTagsSection
				value={form.values.provisioner_tags}
				onChange={(tags) => form.setFieldValue("provisioner_tags", tags)}
				field={getFieldHelpers("provisioner_tags")}
			/>

			<FormSection
				title="Destroy protection"
				description="Destroy protection refuses a destroy and a delete while workspaces depend on the foundation."
			>
				<FormFields>
					<div className="flex items-start gap-2">
						<Switch
							id={destroyProtectionId}
							checked={form.values.prevent_destroy_with_workspaces}
							onCheckedChange={(checked) =>
								form.setFieldValue("prevent_destroy_with_workspaces", checked)
							}
							disabled={form.isSubmitting || !canChangeDestroyProtection}
						/>
						<Label htmlFor={destroyProtectionId}>
							<StackLabel>
								Destroy protection
								{!canChangeDestroyProtection && (
									<StackLabelHelperText>
										Changing destroy protection needs the apply permission.
									</StackLabelHelperText>
								)}
							</StackLabel>
						</Label>
					</div>
				</FormFields>
			</FormSection>

			<FormFooter>
				<Button type="submit" disabled={!form.dirty || form.isSubmitting}>
					<Spinner loading={form.isSubmitting} />
					Save
				</Button>
			</FormFooter>
		</HorizontalForm>
	);
};
