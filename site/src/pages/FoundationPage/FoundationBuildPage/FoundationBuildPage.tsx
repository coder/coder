import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { useNavigate, useParams, useSearchParams } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	cancelFoundationBuild,
	createFoundationApply,
	createFoundationDestroy,
	foundationBuild,
	foundationVersion,
	latestFoundationBuilds,
} from "#/api/queries/foundations";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { toast } from "#/components/Toaster/toast";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { canStartFoundationPlan } from "#/modules/foundations/foundationState";
import { useFoundationBuildLogs } from "#/modules/foundations/useFoundationBuildLogs";
import { useStartFoundationPlan } from "#/modules/foundations/useStartFoundationPlan";
import { linkToFoundationBuild } from "#/modules/navigation";
import { useFoundationLayoutContext } from "#/pages/FoundationPage/FoundationLayout";
import { pageTitle } from "#/utils/page";
import { foundationBuildTabs, selectedFoundationBuildTab } from "./buildTabs";
import { FoundationBuildPageView } from "./FoundationBuildPageView";

type FoundationBuildPageProps = {
	now?: Date;
};

const FoundationBuildPage: React.FC<FoundationBuildPageProps> = ({
	now = new Date(),
}) => {
	const queryClient = useQueryClient();
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const pickedTab = searchParams.get("tab");
	const { buildNumber = "" } = useParams();
	const {
		foundation,
		organizationName: organization,
		foundationName,
		permissions,
	} = useFoundationLayoutContext();
	const buildQuery = useQuery(
		foundationBuild(queryClient, organization, foundationName, buildNumber),
	);
	const build = buildQuery.data;
	const versionQuery = useQuery({
		...foundationVersion(
			organization,
			foundationName,
			build?.foundation_version_id ?? "",
		),
		enabled:
			build !== undefined &&
			selectedFoundationBuildTab(build, pickedTab) === "files",
	});
	const buildsQuery = useQuery(
		latestFoundationBuilds(organization, foundationName),
	);
	const reviewedPlanId = build?.plan_build_id;
	const reviewedPlanQuery = useQuery({
		...foundationBuild(
			queryClient,
			organization,
			foundationName,
			reviewedPlanId ?? "",
		),
		enabled: Boolean(reviewedPlanId),
	});
	const { logs, hasFailed: logsFailed } = useFoundationBuildLogs(
		organization,
		foundationName,
		build,
	);
	const cancelMutation = useMutation(
		cancelFoundationBuild(queryClient, organization, foundationName),
	);
	const { startPlan, isPlanning } = useStartFoundationPlan(
		organization,
		foundationName,
	);
	const applyMutation = useMutation(
		createFoundationApply(queryClient, organization, foundationName),
	);
	const destroyMutation = useMutation(
		createFoundationDestroy(queryClient, organization, foundationName),
	);
	const [isApplyDialogOpen, setIsApplyDialogOpen] = useState(false);

	if (!build) {
		return buildQuery.error ? (
			<ErrorAlert error={buildQuery.error} />
		) : (
			<Loader />
		);
	}

	const cancel = (force: boolean) => {
		cancelMutation.mutate(
			{ buildId: build.id, force },
			{
				onError: (error) => {
					toast.error(getErrorMessage(error, "Unable to cancel the build."), {
						description: getErrorDetail(error),
					});
				},
			},
		);
	};

	const runMutation =
		build.plan_mode === "destroy" ? destroyMutation : applyMutation;

	const openApplyDialog = () => {
		runMutation.reset();
		setIsApplyDialogOpen(true);
		void buildQuery.refetch();
	};

	const confirmApply = () => {
		runMutation.mutate(build.id, {
			onSuccess: (created) => {
				setIsApplyDialogOpen(false);
				navigate(
					linkToFoundationBuild(
						organization,
						foundationName,
						created.build_number,
					),
				);
			},
			onError: () => {
				void buildQuery.refetch();
			},
		});
	};

	return (
		<>
			<title>
				{pageTitle(
					foundationBuildName(build),
					foundation.display_name || foundation.name,
				)}
			</title>
			<FoundationBuildPageView
				organizationName={organization}
				foundationName={foundationName}
				foundation={foundation}
				build={build}
				builds={buildsQuery.data}
				error={buildQuery.error ?? reviewedPlanQuery.error ?? buildsQuery.error}
				version={versionQuery}
				reviewedPlan={reviewedPlanId ? reviewedPlanQuery : undefined}
				logs={logs}
				logsFailed={logsFailed}
				tabs={foundationBuildTabs(build)}
				tab={selectedFoundationBuildTab(build, pickedTab)}
				canCancel={
					build.action === "plan"
						? permissions.canUpdateFoundation
						: permissions.canApplyFoundation
				}
				isCanceling={cancelMutation.isPending}
				onCancel={() => cancel(false)}
				onForceCancel={() => cancel(true)}
				canPlanAgain={canStartFoundationPlan(foundation, permissions)}
				isPlanning={isPlanning}
				onPlanAgain={() =>
					startPlan(build.plan_mode ?? "normal", build.foundation_version_id)
				}
				canApplyFoundation={permissions.canApplyFoundation}
				isApplyDialogOpen={isApplyDialogOpen}
				isApplying={runMutation.isPending}
				applyError={runMutation.error}
				onOpenApplyDialog={openApplyDialog}
				onCloseApplyDialog={() => setIsApplyDialogOpen(false)}
				onConfirmApply={confirmApply}
				now={now}
			/>
		</>
	);
};

export default FoundationBuildPage;
