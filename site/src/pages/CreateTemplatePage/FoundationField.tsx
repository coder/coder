import { useState } from "react";
import { useQuery } from "react-query";
import { getErrorMessageWithDetail, getErrorStatus } from "#/api/errors";
import { checkAuthorization } from "#/api/queries/authCheck";
import { foundations as foundationsQuery } from "#/api/queries/foundations";
import { FormFields, FormSection } from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { FoundationSelect } from "#/modules/foundations/FoundationSelect";
import { foundationUsePermissionChecks } from "#/modules/permissions/foundations";
import type { FormHelpers } from "#/utils/formUtils";

type FoundationFieldProps = {
	/** The form's helpers for `foundation_id`, with its validation error. */
	field: FormHelpers;
	/**
	 * The organization the template is created in, by ID or name. Undefined
	 * until one is picked.
	 */
	organization: string | undefined;
	value: string | undefined;
	onChange: (foundationId: string | undefined) => void;
	disabled: boolean;
	/** The error from creating the template, if creating it failed. */
	submitError: unknown;
};

/** Picks an optional foundation for a new template to attach to. */
export const FoundationField: React.FC<FoundationFieldProps> = ({
	field,
	organization,
	value,
	onChange,
	disabled,
	submitError,
}) => {
	// The server's reason applies to the foundation it rejected, so picking
	// another one dismisses it until the next attempt fails.
	const [dismissedError, setDismissedError] = useState<unknown>();
	const foundationsResult = useQuery({
		...foundationsQuery(organization ?? ""),
		enabled: organization !== undefined,
	});
	const foundations = foundationsResult.data ?? [];
	const canUseQuery = useQuery({
		...checkAuthorization({
			checks: foundationUsePermissionChecks(foundations),
		}),
		enabled: foundations.length > 0,
	});

	const getErrorText = (): React.ReactNode => {
		if (value === undefined || submitError === dismissedError) {
			return undefined;
		}
		if (field.error) {
			return field.helperText;
		}
		const status = getErrorStatus(submitError);
		// Missing permission to use the foundation and a Destroy in progress
		// come back without a validation error on the field.
		if (status === 403 || status === 409) {
			return getErrorMessageWithDetail(
				submitError,
				"The foundation can't be used.",
			);
		}
		return undefined;
	};
	const errorText = getErrorText();

	const getHelp = (): string => {
		if (organization === undefined) {
			return "Select an organization to see its foundations.";
		}
		if (foundationsResult.isLoading) {
			return "Loading the organization's foundations.";
		}
		if (foundationsResult.isError) {
			return "The organization's foundations could not be loaded.";
		}
		if (foundations.length === 0) {
			return "This organization has no foundations you can view.";
		}
		if (canUseQuery.isError) {
			return "Your permission to use these foundations could not be checked.";
		}
		return "The first version is imported with the foundation's current outputs, so Terraform that reads them is checked before the template exists.";
	};

	return (
		<FormSection
			title="Foundation"
			description="Workspaces of a template attached to a foundation read its outputs through the coder_foundation data source, and the foundation's next Apply covers them."
		>
			<FormFields>
				<FormField
					field={{
						...field,
						error: Boolean(errorText),
						helperText: errorText || getHelp(),
					}}
					label="Foundation"
					control={(controlProps) => (
						<FoundationSelect
							{...controlProps}
							className={
								controlProps["aria-invalid"]
									? "border-border-destructive"
									: undefined
							}
							allowNone
							foundations={foundationsResult.data}
							canUseByFoundationId={canUseQuery.data}
							value={value}
							onValueChange={(foundationId) => {
								setDismissedError(submitError);
								onChange(foundationId);
							}}
							// A copied template's foundation stays clearable even
							// when the organization has none the user can read.
							disabled={
								disabled || (foundations.length === 0 && value === undefined)
							}
						/>
					)}
				/>
			</FormFields>
		</FormSection>
	);
};
