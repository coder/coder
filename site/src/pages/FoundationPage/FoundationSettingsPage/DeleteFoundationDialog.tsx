import { useId, useState } from "react";
import type { DeleteFoundationOptions, Foundation } from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import {
	DeleteConfirmationField,
	useDeleteConfirmation,
} from "#/components/Dialog/DeleteDialog/DeleteConfirmationField";
import {
	Dialog,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
} from "#/components/Dialog/Dialog";
import { Label } from "#/components/Label/Label";
import { Spinner } from "#/components/Spinner/Spinner";
import { missingDeletePermissions } from "./missingDeletePermissions";

type DeleteFoundationDialogProps = {
	foundation: Foundation;
	canApply: boolean;
	canAttach: boolean;
	isOpen: boolean;
	isDeleting: boolean;
	error: unknown;
	onCancel: () => void;
	onConfirm: (options: DeleteFoundationOptions) => void;
};

/** Asks for the foundation's name and the delete's options. */
export const DeleteFoundationDialog: React.FC<DeleteFoundationDialogProps> = ({
	isOpen,
	onCancel,
	...props
}) => {
	return (
		<Dialog
			open={isOpen}
			onOpenChange={(open) => {
				if (!open && !props.isDeleting) {
					onCancel();
				}
			}}
		>
			<DialogContent variant="destructive">
				<DialogHeader>
					<DialogTitle>Delete foundation</DialogTitle>
					<DialogDescription>
						Deleting this foundation is irreversible.
					</DialogDescription>
				</DialogHeader>
				<DeleteFoundationDialogBody {...props} onCancel={onCancel} />
			</DialogContent>
		</Dialog>
	);
};

type DeleteFoundationDialogBodyProps = Omit<
	DeleteFoundationDialogProps,
	"isOpen"
>;

const DeleteFoundationDialogBody: React.FC<DeleteFoundationDialogBodyProps> = ({
	foundation,
	canApply,
	canAttach,
	isDeleting,
	error,
	onCancel,
	onConfirm,
}) => {
	const forceId = useId();
	const orphanId = useId();
	const confirmation = useDeleteConfirmation(foundation.name, true);
	const [force, setForce] = useState(false);
	const [orphan, setOrphan] = useState(false);
	const attachedTemplateCount =
		foundation.templates?.filter((template) => template.attached).length ?? 0;
	const missingPermissions = missingDeletePermissions(
		foundation,
		canApply,
		canAttach,
	);

	if (missingPermissions.length > 0) {
		return (
			<>
				<Alert>
					Deleting this foundation needs the {missingPermissions.join(" and ")}{" "}
					{missingPermissions.length === 1 ? "permission" : "permissions"}.
				</Alert>
				<DialogFooter>
					<Button variant="outline" onClick={onCancel}>
						Close
					</Button>
				</DialogFooter>
			</>
		);
	}

	return (
		<form
			className="flex flex-col gap-6"
			onSubmit={(event) => {
				event.preventDefault();
				if (confirmation.confirmed && !isDeleting) {
					onConfirm({ force, orphan });
				}
			}}
		>
			{Boolean(error) && <ErrorAlert error={error} />}

			<p className="m-0 text-sm text-content-secondary">
				Type <strong className="text-content-primary">{foundation.name}</strong>{" "}
				below to confirm.
			</p>
			<DeleteConfirmationField
				confirmation={confirmation}
				label="Name of the foundation to delete"
				entity="foundation"
			/>

			{attachedTemplateCount > 0 && (
				<div className="flex items-center gap-2">
					<Checkbox
						id={forceId}
						checked={force}
						onCheckedChange={(checked) => setForce(checked === true)}
					/>
					<Label htmlFor={forceId}>
						{attachedTemplateCount === 1
							? "Detach the attached template"
							: `Detach the ${attachedTemplateCount} attached templates`}
					</Label>
				</div>
			)}
			{(Boolean(foundation.state_build_id) ||
				foundation.state_may_be_incomplete) && (
				<div className="flex items-center gap-2">
					<Checkbox
						id={orphanId}
						checked={orphan}
						onCheckedChange={(checked) => setOrphan(checked === true)}
					/>
					<Label htmlFor={orphanId}>
						Delete and leave the resources in place
					</Label>
				</div>
			)}

			<DialogFooter>
				<Button
					type="button"
					variant="outline"
					disabled={isDeleting}
					onClick={onCancel}
				>
					Cancel
				</Button>
				<Button
					type="submit"
					variant="destructive"
					disabled={!confirmation.confirmed || isDeleting}
				>
					<Spinner loading={isDeleting} />
					Delete
				</Button>
			</DialogFooter>
		</form>
	);
};
