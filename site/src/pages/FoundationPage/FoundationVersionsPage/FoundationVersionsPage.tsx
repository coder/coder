import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	createFoundationVersion,
	foundationVersions,
} from "#/api/queries/foundations";
import type { FoundationVersion } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { ApplyFoundationDialog } from "#/modules/foundations/ApplyFoundationDialog";
import { getFoundationCLICommand } from "#/modules/foundations/cliCommand";
import {
	toastPlanError,
	useCreateFoundationBuild,
} from "#/modules/foundations/useCreateFoundationBuild";
import { pageTitle } from "#/utils/page";
import { useFoundationLayoutContext } from "../FoundationLayout";
import { FoundationVersionsPageView } from "./FoundationVersionsPageView";

type ApplyTarget = {
	version: FoundationVersion;
	restoredFrom?: FoundationVersion;
};

const FoundationVersionsPage: React.FC = () => {
	const { foundation, organizationName, permissions } =
		useFoundationLayoutContext();
	const { showOrganizations } = useDashboard();
	const queryClient = useQueryClient();
	const versionsQuery = useQuery(foundationVersions(foundation.id));
	const planMutation = useCreateFoundationBuild(foundation, organizationName);
	const restoreMutation = useMutation(
		createFoundationVersion(queryClient, foundation.id),
	);
	// The target outlives the dialog's open state so the dialog keeps its
	// content while it animates closed.
	const [applyTarget, setApplyTarget] = useState<ApplyTarget>();
	const [isApplyDialogOpen, setIsApplyDialogOpen] = useState(false);

	const openApplyDialog = (target: ApplyTarget) => {
		setApplyTarget(target);
		setIsApplyDialogOpen(true);
	};

	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Versions")}
			</title>
			<FoundationVersionsPageView
				foundation={foundation}
				pushCommand={getFoundationCLICommand(
					"push",
					foundation,
					organizationName,
					showOrganizations,
				)}
				versions={versionsQuery.data}
				error={versionsQuery.error}
				canPlan={permissions.updateFoundation}
				canRestore={permissions.updateFoundation}
				canApply={permissions.applyFoundation}
				isPlanning={planMutation.isPending}
				isRestoring={restoreMutation.isPending}
				onPlan={(version) =>
					planMutation.createBuild(
						{ action: "plan", version_id: version.id },
						{ onError: toastPlanError },
					)
				}
				onRestore={(version) =>
					restoreMutation.mutate(
						{ from_version_id: version.id },
						{
							onSuccess: (restored) => {
								if (permissions.applyFoundation) {
									openApplyDialog({ version: restored, restoredFrom: version });
									return;
								}
								toast.success(
									`Version "${version.name}" was restored as "${restored.name}".`,
									{
										description:
											"Someone with permission to apply the foundation can apply it.",
									},
								);
							},
							onError: (error) => {
								toast.error(
									getErrorMessage(error, "Failed to restore the version."),
									{ description: getErrorDetail(error) },
								);
							},
						},
					)
				}
				onApply={(version) => openApplyDialog({ version })}
			/>
			{permissions.applyFoundation && (
				<ApplyFoundationDialog
					foundation={foundation}
					organizationName={organizationName}
					open={isApplyDialogOpen}
					onClose={() => setIsApplyDialogOpen(false)}
					versionId={applyTarget?.version.id}
					restoredFrom={applyTarget?.restoredFrom}
					canPlan={permissions.updateFoundation}
				/>
			)}
		</>
	);
};

export default FoundationVersionsPage;
