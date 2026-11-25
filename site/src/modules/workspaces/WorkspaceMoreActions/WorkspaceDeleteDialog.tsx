import dayjs from "dayjs";
import { useId, useState } from "react";
import type {
	CreateWorkspaceBuildRequest,
	Workspace,
} from "#/api/typesGenerated";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import {
	DeleteConfirmationField,
	useDeleteConfirmation,
} from "#/components/Dialog/DeleteDialog/DeleteConfirmationField";
import { Link } from "#/components/Link/Link";
import { docs } from "#/utils/docs";

const warnBoxClassName =
	"mt-6 flex gap-2 rounded-lg border border-border-warning bg-surface-orange p-3 leading-snug text-content-warning";

type WorkspaceDeleteDialogProps = {
	workspace: Workspace;
	/**
	 * Prefix the workspace name with its owner's username, in both the displayed
	 * and the required confirmation text. Set this when the workspace belongs to
	 * another user so it cannot be confused with a similarly named one.
	 */
	showOwner: boolean;
	canDeleteFailedWorkspace: boolean;
	isOpen: boolean;
	onCancel: () => void;
	onConfirm: (arg: CreateWorkspaceBuildRequest["orphan"]) => void;
};

export const WorkspaceDeleteDialog: React.FC<WorkspaceDeleteDialogProps> = ({
	workspace,
	showOwner,
	canDeleteFailedWorkspace,
	isOpen,
	onCancel,
	onConfirm,
}) => {
	const orphanId = useId();

	const workspaceName = showOwner
		? `${workspace.owner_name}/${workspace.name}`
		: workspace.name;
	const confirmation = useDeleteConfirmation(workspaceName, isOpen);
	const [orphanWorkspace, setOrphanWorkspace] =
		useState<CreateWorkspaceBuildRequest["orphan"]>(false);
	const [prevIsOpen, setPrevIsOpen] = useState(isOpen);

	// The dialog stays mounted while closed, so clear the checkbox on close.
	if (isOpen !== prevIsOpen) {
		setPrevIsOpen(isOpen);
		if (!isOpen) {
			setOrphanWorkspace(false);
		}
	}

	const confirm = () => onConfirm(orphanWorkspace);

	const onSubmit = (event: React.FormEvent) => {
		event.preventDefault();
		if (confirmation.confirmed) {
			confirm();
		}
	};

	// Orphaning is sort of a "last resort" that should really only
	// be used under the following circumstances:
	// a) Terraform is failing to apply while deleting, which
	//    usually means that builds are failing as well.
	// b) No provisioner is available to delete the workspace, which will
	//    cause the job to remain in the "pending" state indefinitely.
	//    The assumption here is that an admin will cancel the job, in which
	//    case we want to allow them to perform an orphan-delete.
	const canOrphan =
		canDeleteFailedWorkspace &&
		(workspace.latest_build.status === "failed" ||
			workspace.latest_build.status === "canceled");

	return (
		<ConfirmDialog
			type="delete"
			hideCancel={false}
			open={isOpen}
			title="Delete workspace"
			onConfirm={confirm}
			onClose={onCancel}
			disabled={!confirmation.confirmed}
			description={
				<>
					<div className="flex items-center justify-between rounded-md border p-4 mb-5 leading-snug">
						<div>
							<p className="m-0 text-base font-semibold text-content-primary">
								{workspaceName}
							</p>
							<p className="m-0 text-xs text-content-secondary">workspace</p>
						</div>
						<div className="text-right">
							<p className="m-0 text-xs text-content-primary">
								{dayjs(workspace.created_at).fromNow()}
							</p>
							<p className="m-0 text-xs text-content-secondary">created</p>
						</div>
					</div>

					<p>Deleting this workspace is irreversible!</p>
					<p>
						Type &ldquo;<strong>{workspaceName}</strong>&rdquo; below to
						confirm:
					</p>

					<form className="mt-2 flex flex-col gap-2" onSubmit={onSubmit}>
						<DeleteConfirmationField
							confirmation={confirmation}
							label="Workspace name"
							entity="workspace"
						/>

						{canOrphan && (
							<div className={warnBoxClassName}>
								<label
									htmlFor={orphanId}
									className="flex items-start gap-2 cursor-pointer"
								>
									<Checkbox
										id={orphanId}
										name="orphan_resources"
										checked={orphanWorkspace}
										onCheckedChange={(checked) => {
											setOrphanWorkspace(checked === true);
										}}
										data-testid="orphan-checkbox"
										className="mt-0.5 border-border-warning hover:enabled:border-border-warning data-[state=checked]:bg-border-warning data-[state=checked]:border-border-warning data-[state=checked]:text-content-invert hover:data-[state=checked]:bg-border-warning hover:data-[state=checked]:border-border-warning"
									/>
									<span>
										<span className="block text-sm font-semibold">
											Orphan resources
										</span>
										<span className="mt-1 block text-xs text-content-secondary">
											As a Template Admin, you may skip resource cleanup to
											delete a failed workspace. Resources such as volumes and
											virtual machines will not be destroyed.{" "}
											<Link
												href={docs(
													"/workspaces/workspace-management#workspace-resources",
												)}
												target="_blank"
												rel="noreferrer"
												size="sm"
											>
												Learn more
											</Link>
										</span>
									</span>
								</label>
							</div>
						)}
					</form>
				</>
			}
		/>
	);
};
