import { useFormik } from "formik";
import { useId } from "react";
import type { PublishTemplateDraftRequest } from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { FormFields } from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { Label } from "#/components/Label/Label";
import { Textarea } from "#/components/Textarea/Textarea";
import { getFormHelpers } from "#/utils/formUtils";

type PublishDraftDialogProps = {
	/** Built by the server from the summaries of the accepted changes. */
	suggestedMessage: string;
	/** The template's active version is no longer the one the draft started from. */
	baseChanged: boolean;
	isPublishing: boolean;
	error: unknown;
	onClose: () => void;
	/** Where focus goes when the dialog closes. It has no trigger of its own. */
	returnFocusTo: React.RefObject<HTMLElement | null>;
	onConfirm: (request: PublishTemplateDraftRequest) => void;
};

/**
 * Asks for the details of the version a draft is published as. Render it only
 * while it is open, so each opening starts from the current suggestion.
 */
export const PublishDraftDialog: React.FC<PublishDraftDialogProps> = ({
	suggestedMessage,
	baseChanged,
	isPublishing,
	error,
	onClose,
	returnFocusTo,
	onConfirm,
}) => {
	const form = useFormik({
		initialValues: {
			name: "",
			message: suggestedMessage,
			make_active: false,
		},
		onSubmit: (values) =>
			onConfirm({
				name: values.name.trim(),
				message: values.message,
				make_active: values.make_active,
			}),
	});
	const getFieldHelpers = getFormHelpers(form, error);
	const messageField = getFieldHelpers("message");
	const id = useId();
	const messageId = `${id}-message`;
	const makeActiveId = `${id}-make-active`;
	// The error of a publish shows only in this dialog, so it stays open
	// until the publish ends.
	const handleClose = () => {
		if (!isPublishing) {
			onClose();
		}
	};

	return (
		<ConfirmDialog
			open
			type="success"
			title="Publish template version"
			confirmText={baseChanged ? "Publish anyway" : "Publish"}
			confirmLoading={isPublishing}
			hideCancel={false}
			onClose={handleClose}
			onCloseAutoFocus={(event) => {
				event.preventDefault();
				returnFocusTo.current?.focus();
			}}
			onConfirm={() => void form.submitForm()}
			description={
				<form onSubmit={form.handleSubmit} className="flex flex-col gap-4">
					<p className="m-0">
						The checked files of this draft become a new version of the
						template.
					</p>
					{baseChanged && (
						<Alert severity="warning">
							<AlertTitle>
								The template changed since this draft started
							</AlertTitle>
							<AlertDescription>
								Another version became active after you opened this session.
								This draft does not include its changes.
							</AlertDescription>
						</Alert>
					)}
					{Boolean(error) && <ErrorAlert error={error} />}
					<FormFields>
						<FormField
							field={getFieldHelpers("name", {
								helperText: "Leave empty to get a generated name.",
							})}
							label="Version name"
							disabled={isPublishing}
						/>
						<div className="flex flex-col gap-2">
							<Label htmlFor={messageId}>Message</Label>
							<Textarea
								id={messageId}
								name={messageField.name}
								value={messageField.value ?? ""}
								onChange={messageField.onChange}
								onBlur={messageField.onBlur}
								disabled={isPublishing}
								rows={5}
							/>
						</div>
						<div className="flex items-center gap-2">
							<Checkbox
								id={makeActiveId}
								name="make_active"
								checked={form.values.make_active}
								disabled={isPublishing}
								onCheckedChange={(checked) => {
									void form.setFieldValue("make_active", Boolean(checked));
								}}
							/>
							<Label htmlFor={makeActiveId} className="cursor-pointer">
								Make this the active version
							</Label>
						</div>
					</FormFields>
				</form>
			}
		/>
	);
};
