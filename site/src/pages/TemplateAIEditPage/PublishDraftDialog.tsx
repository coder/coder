import { useFormik } from "formik";
import { useId, useState } from "react";
import type { PublishTemplateDraftRequest } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { FormFields } from "#/components/Form/Form";
import { FormField } from "#/components/FormField/FormField";
import { Label } from "#/components/Label/Label";
import { Textarea } from "#/components/Textarea/Textarea";
import { getFormHelpers } from "#/utils/formUtils";
import { TemplateChangedAlert } from "./TemplateChangedAlert";

type PublishDraftDialogProps = {
	/** Built by the server from the summaries of the accepted changes. */
	suggestedMessage: string;
	/** The template's active version is no longer the one the draft started from. */
	templateChanged: boolean;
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
	templateChanged,
	isPublishing,
	error,
	onClose,
	returnFocusTo,
	onConfirm,
}) => {
	// The dialog decides whether to warn at two moments only: when it opens,
	// and when the server refuses a publish. The draft is also read again in
	// the background, and such a read must not turn the button into "Publish
	// anyway" just as the user clicks it. A refused publish reads the draft
	// again before its error arrives here, so the warning then shows together
	// with that error, and it stays while the next attempt runs.
	const [shown, setShown] = useState({ warnsOfChange: templateChanged, error });
	if (error && error !== shown.error) {
		setShown({
			warnsOfChange: shown.warnsOfChange || templateChanged,
			error,
		});
	}
	const { warnsOfChange } = shown;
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
				accept_template_change: warnsOfChange,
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
			confirmText={warnsOfChange ? "Publish anyway" : "Publish"}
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
					{warnsOfChange && <TemplateChangedAlert />}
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
