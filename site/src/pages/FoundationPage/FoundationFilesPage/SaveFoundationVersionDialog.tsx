import { useFormik } from "formik";
import { useId } from "react";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { Label } from "#/components/Label/Label";
import { Textarea } from "#/components/Textarea/Textarea";
import { useOpenerFocusReturn } from "#/modules/foundations/useOpenerFocusReturn";

type SaveFoundationVersionDialogProps = {
	open: boolean;
	isSaving: boolean;
	onClose: () => void;
	onConfirm: (message: string) => void;
};

/**
 * Asks for an optional message before the edited files are saved as a new
 * version. The message survives a failed save, which closes the dialog
 * without calling `onClose`.
 */
export const SaveFoundationVersionDialog: React.FC<
	SaveFoundationVersionDialogProps
> = ({ open, isSaving, onClose, onConfirm }) => {
	const focusReturn = useOpenerFocusReturn();
	const form = useFormik({
		initialValues: { message: "" },
		onSubmit: ({ message }) => onConfirm(message),
	});
	const messageId = useId();

	return (
		<ConfirmDialog
			{...focusReturn}
			open={open}
			onClose={() => {
				// The editor switches to the saved version when the save
				// finishes, which would drop edits made after closing.
				if (isSaving) {
					return;
				}
				form.resetForm();
				onClose();
			}}
			onConfirm={form.submitForm}
			confirmLoading={isSaving}
			type="success"
			hideCancel={false}
			confirmText="Save"
			title="Save new version"
			description={
				<div className="flex flex-col gap-4">
					<p>
						Saving creates an immutable version of these files. It does not
						change any infrastructure until you plan and apply it.
					</p>
					<div className="flex flex-col gap-2">
						<Label htmlFor={messageId}>Message (optional)</Label>
						<Textarea
							{...form.getFieldProps("message")}
							id={messageId}
							placeholder="Describe what changed"
							disabled={isSaving}
							rows={4}
						/>
					</div>
				</div>
			}
		/>
	);
};
