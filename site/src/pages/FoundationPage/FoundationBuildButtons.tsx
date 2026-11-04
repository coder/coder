import { useState } from "react";
import type { FoundationImpactAction } from "#/api/api";
import type { Foundation } from "#/api/typesGenerated";
import { ApplyFoundationDialog } from "#/modules/foundations/ApplyFoundationDialog";
import { BuildActionButton } from "#/modules/foundations/BuildActionButton";
import {
	getApplyBlockedReason,
	getDestroyBlockedReason,
} from "#/modules/foundations/builds";
import { DestroyFoundationDialog } from "#/modules/foundations/DestroyFoundationDialog";
import {
	toastPlanError,
	useCreateFoundationBuild,
} from "#/modules/foundations/useCreateFoundationBuild";
import type { FoundationPermissions } from "#/modules/permissions/foundations";

type FoundationBuildButtonsProps = {
	foundation: Foundation;
	organizationName: string;
	permissions: FoundationPermissions;
};

/**
 * Starts a Plan of the latest version, or opens the Apply or Destroy dialog,
 * for users with the permission each one takes.
 */
export const FoundationBuildButtons: React.FC<FoundationBuildButtonsProps> = ({
	foundation,
	organizationName,
	permissions,
}) => {
	const [openDialog, setOpenDialog] = useState<FoundationImpactAction>();
	const planMutation = useCreateFoundationBuild(foundation, organizationName);

	return (
		<>
			{permissions.updateFoundation && (
				<BuildActionButton
					variant="outline"
					disabledReason={
						foundation.latest_version_id
							? undefined
							: "Create a version before you plan."
					}
					isLoading={planMutation.isPending}
					onClick={() =>
						planMutation.createBuild(
							{ action: "plan" },
							{ onError: toastPlanError },
						)
					}
				>
					Plan
				</BuildActionButton>
			)}
			{permissions.applyFoundation && (
				<>
					<BuildActionButton
						disabledReason={getApplyBlockedReason(foundation)}
						onClick={() => setOpenDialog("apply")}
					>
						Apply&hellip;
					</BuildActionButton>
					<BuildActionButton
						variant="destructive"
						disabledReason={getDestroyBlockedReason(foundation)}
						onClick={() => setOpenDialog("destroy")}
					>
						Destroy&hellip;
					</BuildActionButton>
					<ApplyFoundationDialog
						foundation={foundation}
						organizationName={organizationName}
						open={openDialog === "apply"}
						onClose={() => setOpenDialog(undefined)}
						canPlan={permissions.updateFoundation}
					/>
					<DestroyFoundationDialog
						foundation={foundation}
						organizationName={organizationName}
						open={openDialog === "destroy"}
						onClose={() => setOpenDialog(undefined)}
					/>
				</>
			)}
		</>
	);
};
