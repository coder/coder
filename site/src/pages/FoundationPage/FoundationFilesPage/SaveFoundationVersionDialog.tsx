import { useFormik } from "formik";
import type { FoundationVersionPushRequest } from "#/api/queries/foundations";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
} from "#/components/Dialog/Dialog";
import { FormField } from "#/components/FormField/FormField";
import { Spinner } from "#/components/Spinner/Spinner";
import { Textarea } from "#/components/Textarea/Textarea";
import { getFormHelpers } from "#/utils/formUtils";

type SaveFoundationVersionDialogProps = {
	open: boolean;
	isSaving: boolean;
	error: unknown;
	onClose: () => void;
	onSave: (request: FoundationVersionPushRequest) => void;
};

/** Asks for the name and message of the version that a save pushes. */
export const SaveFoundationVersionDialog: React.FC<
	SaveFoundationVersionDialogProps
> = ({ open, onClose, ...props }) => {
	return (
		<Dialog
			open={open}
			onOpenChange={(isOpen) => {
				if (!isOpen && !props.isSaving) {
					onClose();
				}
			}}
		>
			<DialogContent>
				<DialogHeader>
					<DialogTitle>Save version</DialogTitle>
					<DialogDescription>
						The files are saved as a new version of the foundation.
					</DialogDescription>
				</DialogHeader>
				<SaveFoundationVersionForm {...props} onClose={onClose} />
			</DialogContent>
		</Dialog>
	);
};

type SaveFoundationVersionFormProps = Omit<
	SaveFoundationVersionDialogProps,
	"open"
>;

const SaveFoundationVersionForm: React.FC<SaveFoundationVersionFormProps> = ({
	isSaving,
	error,
	onClose,
	onSave,
}) => {
	const form = useFormik({
		initialValues: { name: "", message: "" },
		onSubmit: ({ name, message }) => {
			onSave({
				...(name ? { name } : {}),
				...(message ? { message } : {}),
			});
		},
	});
	const getFieldHelpers = getFormHelpers(form, error);
	const messageField = getFieldHelpers("message");

	return (
		<form className="flex flex-col gap-6" onSubmit={form.handleSubmit}>
			{Boolean(error) && <ErrorAlert error={error} />}
			<FormField
				field={getFieldHelpers("name")}
				label="Name"
				description="A name is generated when this is empty."
				disabled={isSaving}
			/>
			<FormField
				field={messageField}
				label="Message"
				control={(controlProps) => (
					<Textarea
						{...controlProps}
						name={messageField.name}
						value={messageField.value ?? ""}
						onChange={messageField.onChange}
						onBlur={messageField.onBlur}
						disabled={isSaving}
						rows={3}
					/>
				)}
			/>
			<DialogFooter>
				<Button
					type="button"
					variant="outline"
					disabled={isSaving}
					onClick={onClose}
				>
					Cancel
				</Button>
				<Button type="submit" disabled={isSaving}>
					<Spinner loading={isSaving} />
					Save
				</Button>
			</DialogFooter>
		</form>
	);
};
