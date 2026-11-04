import { useFormik } from "formik";
import type { MutateOptions } from "react-query";
import { isApiValidationError } from "#/api/errors";
import type { Foundation, UpdateFoundationRequest } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { FormFooter, HorizontalForm } from "#/components/Form/Form";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	FoundationSettingsFields,
	type FoundationSettingsValues,
	foundationSettingsValidationSchema,
} from "#/modules/foundations/FoundationSettingsFields";

type FoundationSettingsFormProps = {
	foundation: Foundation;
	canApply: boolean;
	isSubmitting: boolean;
	error: unknown;
	onSubmit: (
		request: UpdateFoundationRequest,
		options: MutateOptions<Foundation, unknown, UpdateFoundationRequest>,
	) => void;
};

/** Edits a foundation's metadata, provisioner tags, and destroy protection. */
export const FoundationSettingsForm: React.FC<FoundationSettingsFormProps> = ({
	foundation,
	canApply,
	isSubmitting,
	error,
	onSubmit,
}) => {
	// Formik keeps these initial values when the foundation refetches, so a
	// background refresh does not discard edits.
	const form = useFormik<FoundationSettingsValues>({
		initialValues: {
			name: foundation.name,
			display_name: foundation.display_name,
			description: foundation.description,
			icon: foundation.icon,
			provisioner_tags: foundation.provisioner_tags,
			prevent_destroy_with_workspaces:
				foundation.prevent_destroy_with_workspaces,
		},
		validationSchema: foundationSettingsValidationSchema,
		onSubmit: (values, helpers) => {
			onSubmit(values, {
				// Saved values become the baseline that Reset returns to.
				onSuccess: () => helpers.resetForm({ values }),
			});
		},
	});

	return (
		<HorizontalForm
			onSubmit={form.handleSubmit}
			aria-label="Foundation settings form"
		>
			{Boolean(error) && !isApiValidationError(error) && (
				<ErrorAlert error={error} />
			)}

			<FoundationSettingsFields
				form={form}
				error={error}
				isSubmitting={isSubmitting}
				canApply={canApply}
			/>

			<FormFooter>
				<Button
					variant="outline"
					disabled={isSubmitting || !form.dirty}
					onClick={() => form.resetForm()}
				>
					Reset
				</Button>
				<Button type="submit" disabled={isSubmitting}>
					<Spinner loading={isSubmitting} />
					Save
				</Button>
			</FormFooter>
		</HorizontalForm>
	);
};
