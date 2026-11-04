import { useId, useState } from "react";
import type { MutateOptions } from "react-query";
import type {
	Foundation,
	FoundationBuild,
	UpdateFoundationRequest,
} from "#/api/typesGenerated";
import { Alert, AlertDescription, AlertTitle } from "#/components/Alert/Alert";
import { Button } from "#/components/Button/Button";
import { DeleteDialog } from "#/components/Dialog/DeleteDialog/DeleteDialog";
import { FormSection, HorizontalForm } from "#/components/Form/Form";
import { FoundationSettingsForm } from "./FoundationSettingsForm";

type FoundationSettingsPageViewProps = {
	foundation: Foundation;
	canUpdate: boolean;
	canApply: boolean;
	canDelete: boolean;
	isUpdating: boolean;
	updateError: unknown;
	onUpdate: (
		request: UpdateFoundationRequest,
		options: MutateOptions<Foundation, unknown, UpdateFoundationRequest>,
	) => void;
	/**
	 * The Destroy that deletes the foundation once it succeeds, when one is
	 * queued or running.
	 */
	deletionBuild: FoundationBuild | undefined;
	isDeleting: boolean;
	onDelete: (
		options: MutateOptions<FoundationBuild | undefined, unknown, Foundation>,
	) => void;
};

/**
 * Shows the settings form and the delete section, each only to users who may
 * use it.
 */
export const FoundationSettingsPageView: React.FC<
	FoundationSettingsPageViewProps
> = ({
	foundation,
	canUpdate,
	canApply,
	canDelete,
	isUpdating,
	updateError,
	onUpdate,
	deletionBuild,
	isDeleting,
	onDelete,
}) => {
	return (
		<div className="flex flex-col gap-12">
			{canUpdate && (
				<FoundationSettingsForm
					foundation={foundation}
					canApply={canApply}
					isSubmitting={isUpdating}
					error={updateError}
					onSubmit={onUpdate}
				/>
			)}
			{canDelete && (
				<DeleteFoundationSection
					foundation={foundation}
					deletionBuild={deletionBuild}
					isDeleting={isDeleting}
					onDelete={onDelete}
				/>
			)}
		</div>
	);
};

type DeleteFoundationSectionProps = Pick<
	FoundationSettingsPageViewProps,
	"foundation" | "deletionBuild" | "isDeleting" | "onDelete"
>;

const DeleteFoundationSection: React.FC<DeleteFoundationSectionProps> = ({
	foundation,
	deletionBuild,
	isDeleting,
	onDelete,
}) => {
	const [isDialogOpen, setIsDialogOpen] = useState(false);
	const messageId = useId();
	const hasActiveBuild =
		Boolean(foundation.active_build_id) || Boolean(deletionBuild);

	return (
		<>
			<HorizontalForm>
				<FormSection
					title="Delete foundation"
					description="Deleting a foundation that still manages infrastructure queues a Destroy first. The foundation is deleted once the Destroy succeeds."
				>
					<div className="flex grow flex-col gap-4">
						{deletionBuild && (
							<Alert severity="info" prominent>
								<AlertTitle>Deleting this foundation</AlertTitle>
								<AlertDescription>
									Destroy #{deletionBuild.build_number} is in progress. The
									foundation is deleted once it succeeds, and stays if it fails.
								</AlertDescription>
							</Alert>
						)}
						<div className="flex items-center justify-between gap-2 rounded-md border border-solid border-border-destructive bg-surface-red p-3 pl-4">
							<span id={messageId}>
								{hasActiveBuild
									? "A build is in progress. You can delete the foundation once it finishes."
									: "Deleting a foundation is irreversible."}
							</span>
							<Button
								variant="destructive"
								className="min-w-fit"
								disabled={hasActiveBuild}
								aria-describedby={messageId}
								onClick={() => setIsDialogOpen(true)}
							>
								Delete foundation
							</Button>
						</div>
					</div>
				</FormSection>
			</HorizontalForm>

			<DeleteDialog
				isOpen={isDialogOpen}
				onConfirm={() =>
					onDelete({
						// A queued Destroy keeps this page open, and the section then
						// shows its progress.
						onSuccess: () => setIsDialogOpen(false),
					})
				}
				onCancel={() => setIsDialogOpen(false)}
				entity="foundation"
				name={foundation.name}
				info="If the foundation still manages infrastructure, a Destroy runs first, and destroy protection applies."
				confirmLoading={isDeleting}
			/>
		</>
	);
};
