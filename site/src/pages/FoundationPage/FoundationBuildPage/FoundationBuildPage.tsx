import { saveAs } from "file-saver";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { Link as RouterLink, useParams } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	cancelFoundationBuild,
	downloadFoundationBuildState,
	foundationBuild,
	foundationBuilds,
} from "#/api/queries/foundations";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { Loader } from "#/components/Loader/Loader";
import { toast } from "#/components/Toaster/toast";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { ApplyFoundationDialog } from "#/modules/foundations/ApplyFoundationDialog";
import {
	foundationBuildRefetchInterval,
	isFoundationBuildActive,
	isPlanApplicable,
} from "#/modules/foundations/builds";
import { getFoundationCLICommand } from "#/modules/foundations/cliCommand";
import { linkToFoundation } from "#/modules/navigation";
import { pageTitle } from "#/utils/page";
import { useFoundationLayoutContext } from "../FoundationLayout";
import { FoundationBuildPageView } from "./FoundationBuildPageView";
import { useFoundationBuildLogs } from "./useFoundationBuildLogs";

const FoundationBuildPage: React.FC = () => {
	const { foundation, organizationName, permissions } =
		useFoundationLayoutContext();
	const { buildNumber = "" } = useParams();
	const { showOrganizations } = useDashboard();
	const queryClient = useQueryClient();
	const [isApplyDialogOpen, setIsApplyDialogOpen] = useState(false);

	// The API addresses builds by ID, so the number in the URL is resolved
	// through the foundation's builds.
	const buildsQuery = useQuery(foundationBuilds(foundation.id));
	const listed = buildsQuery.data?.find(
		(build) => String(build.build_number) === buildNumber,
	);
	const buildQuery = useQuery({
		...foundationBuild(foundation.id, listed?.id ?? ""),
		enabled: Boolean(listed),
		placeholderData: listed,
		refetchInterval: ({ state }) =>
			state.data && isFoundationBuildActive(state.data)
				? foundationBuildRefetchInterval
				: false,
	});
	const build = buildQuery.data;
	const { logs, streamFailed } = useFoundationBuildLogs(build);
	const cancelMutation = useMutation(
		cancelFoundationBuild(queryClient, foundation.id),
	);
	const downloadStateMutation = useMutation(
		downloadFoundationBuildState(foundation.id),
	);

	const buildsPath = `${linkToFoundation(organizationName, foundation.name)}/builds`;

	if (buildsQuery.data && !listed && !buildsQuery.error) {
		// A build that was just created is missing from the cached list until
		// the list refetches.
		return buildsQuery.isFetching ? (
			<Loader />
		) : (
			<EmptyState
				message={`Build #${buildNumber} not found`}
				description="This foundation has no build with that number."
				cta={
					<Button asChild variant="outline">
						<RouterLink to={buildsPath}>All builds</RouterLink>
					</Button>
				}
			/>
		);
	}
	if (!build) {
		const error = buildsQuery.error ?? buildQuery.error;
		return error ? <ErrorAlert error={error} /> : <Loader />;
	}

	return (
		<>
			<title>
				{pageTitle(
					foundation.display_name || foundation.name,
					`Build #${build.build_number}`,
				)}
			</title>
			{buildQuery.error !== null && (
				<ErrorAlert error={buildQuery.error} className="mb-6" />
			)}
			<FoundationBuildPageView
				foundation={foundation}
				build={build}
				logs={logs}
				logStreamFailed={streamFailed}
				reconcileCommand={getFoundationCLICommand(
					"reconcile",
					foundation,
					organizationName,
					showOrganizations,
				)}
				buildsPath={buildsPath}
				// Canceling a build takes the permission that creating it takes.
				canCancel={
					build.action === "plan"
						? permissions.updateFoundation
						: permissions.applyFoundation
				}
				isCanceling={cancelMutation.isPending}
				onCancel={() =>
					cancelMutation.mutate(build.id, {
						onError: (error) => {
							toast.error(
								getErrorMessage(error, "Failed to cancel the build."),
								{
									description: getErrorDetail(error),
								},
							);
						},
					})
				}
				canDownloadState={permissions.applyFoundation}
				isDownloadingState={downloadStateMutation.isPending}
				onDownloadState={() =>
					downloadStateMutation.mutate(build.id, {
						onSuccess: (state) => {
							saveAs(
								state,
								`${foundation.name}-build-${build.build_number}.tfstate.json`,
							);
						},
						onError: (error) => {
							toast.error(
								getErrorMessage(error, "Failed to download the state."),
								{ description: getErrorDetail(error) },
							);
						},
					})
				}
				canApplyPlan={
					permissions.applyFoundation && isPlanApplicable(build, foundation)
				}
				onApplyPlan={() => setIsApplyDialogOpen(true)}
			/>
			{permissions.applyFoundation && (
				<ApplyFoundationDialog
					foundation={foundation}
					organizationName={organizationName}
					open={isApplyDialogOpen}
					onClose={() => setIsApplyDialogOpen(false)}
					planBuild={build}
					canPlan={permissions.updateFoundation}
				/>
			)}
		</>
	);
};

export default FoundationBuildPage;
