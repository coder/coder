import {
	Dialog,
	DialogActions,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
} from "#/components/Dialog/Dialog";
import { useOpenerFocusReturn } from "#/modules/foundations/useOpenerFocusReturn";
import { TemplateFoundationErrorAlert } from "./TemplateFoundationErrorAlert";

type DetachFoundationDialogProps = {
	/** The current foundation's name, or a description when it can't be read. */
	foundationName: string;
	open: boolean;
	onClose: () => void;
	onConfirm: () => void;
	isDetaching: boolean;
	/** Why the last detach failed, if it did. */
	error: unknown;
};

/**
 * Confirms detaching a template from its foundation after explaining which
 * builds stop getting its outputs. A failure shows below the explanation, so
 * it is not read as part of the dialog's description.
 */
export const DetachFoundationDialog: React.FC<DetachFoundationDialogProps> = ({
	foundationName,
	open,
	onClose,
	onConfirm,
	isDetaching,
	error,
}) => {
	const focusReturn = useOpenerFocusReturn();

	return (
		<Dialog
			open={open}
			onOpenChange={(nextOpen) => {
				if (!nextOpen) {
					onClose();
				}
			}}
		>
			<DialogContent variant="destructive" {...focusReturn}>
				<DialogHeader>
					<DialogTitle>Detach from {foundationName}?</DialogTitle>
					<DialogDescription asChild>
						<div className="flex flex-col gap-2">
							<p className="m-0">
								Workspace starts after you detach get no foundation outputs.
								Stops and deletes keep using the outputs each workspace&apos;s
								state was built with.
							</p>
							<p className="m-0">
								{foundationName}&apos;s next Apply stops covering this
								template&apos;s workspaces.
							</p>
						</div>
					</DialogDescription>
				</DialogHeader>

				{error !== null && <TemplateFoundationErrorAlert error={error} />}

				<DialogFooter>
					<DialogActions
						onCancel={onClose}
						onConfirm={onConfirm}
						confirmText="Detach"
						confirmVariant="destructive"
						confirmLoading={isDetaching}
					/>
				</DialogFooter>
			</DialogContent>
		</Dialog>
	);
};
