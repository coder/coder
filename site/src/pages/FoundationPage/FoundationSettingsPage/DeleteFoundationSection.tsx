import { useState } from "react";
import type { DeleteFoundationOptions, Foundation } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { FormSection } from "#/components/Form/Form";
import { DeleteFoundationDialog } from "./DeleteFoundationDialog";

type DeleteFoundationSectionProps = {
	foundation: Foundation;
	canApply: boolean;
	canAttach: boolean;
	isDeleting: boolean;
	error: unknown;
	onDelete: (options: DeleteFoundationOptions) => void;
	onCancelDelete: () => void;
};

/** The delete of a foundation: its button, or why it is disabled, and dialog. */
export const DeleteFoundationSection: React.FC<
	DeleteFoundationSectionProps
> = ({
	foundation,
	canApply,
	canAttach,
	isDeleting,
	error,
	onDelete,
	onCancelDelete,
}) => {
	const [isDialogOpen, setIsDialogOpen] = useState(false);
	const blockedReason = deleteBlockedReason(foundation);

	return (
		<>
			<FormSection
				title="Delete foundation"
				description="Delete the foundation permanently."
			>
				<div className="flex grow items-center justify-between gap-2 rounded-md border border-border-destructive bg-surface-red p-3 pl-4">
					<span>
						{blockedReason ?? "Deleting a foundation is irreversible."}
					</span>
					<Button
						variant="destructive"
						className="min-w-fit"
						disabled={blockedReason !== undefined}
						onClick={() => setIsDialogOpen(true)}
					>
						Delete this foundation
					</Button>
				</div>
			</FormSection>

			<DeleteFoundationDialog
				foundation={foundation}
				canApply={canApply}
				canAttach={canAttach}
				isOpen={isDialogOpen}
				isDeleting={isDeleting}
				error={error}
				onCancel={() => {
					setIsDialogOpen(false);
					onCancelDelete();
				}}
				onConfirm={onDelete}
			/>
		</>
	);
};

const deleteBlockedReason = (foundation: Foundation): string | undefined => {
	if (foundation.in_progress_build_id) {
		return "The foundation can't be deleted while a build is in progress.";
	}
	const hasDependentWorkspaces = foundation.templates?.some(
		(template) => template.dependent_workspaces > 0,
	);
	if (foundation.prevent_destroy_with_workspaces && hasDependentWorkspaces) {
		return "Destroy protection is on and workspaces depend on the foundation.";
	}
	return undefined;
};
