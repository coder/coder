import { useMutation, useQuery, useQueryClient } from "react-query";
import { useParams } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	cancelFoundationBuild,
	foundationBuild,
	foundationVersion,
} from "#/api/queries/foundations";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { toast } from "#/components/Toaster/toast";
import { foundationBuildName } from "#/modules/foundations/foundationBuildName";
import { useFoundationBuildLogs } from "#/modules/foundations/useFoundationBuildLogs";
import { useFoundationLayoutContext } from "#/pages/FoundationPage/FoundationLayout";
import { pageTitle } from "#/utils/page";
import { FoundationBuildPageView } from "./FoundationBuildPageView";

type FoundationBuildPageProps = {
	now?: Date;
};

const FoundationBuildPage: React.FC<FoundationBuildPageProps> = ({
	now = new Date(),
}) => {
	const queryClient = useQueryClient();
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
		enabled: Boolean(build),
	});
	const { logs, hasFailed: logsFailed } = useFoundationBuildLogs(
		organization,
		foundationName,
		build,
	);
	const cancelMutation = useMutation(
		cancelFoundationBuild(queryClient, organization, foundationName),
	);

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
				build={build}
				error={buildQuery.error}
				version={versionQuery}
				logs={logs}
				logsFailed={logsFailed}
				canCancel={
					build.action === "plan"
						? permissions.canUpdateFoundation
						: permissions.canApplyFoundation
				}
				isCanceling={cancelMutation.isPending}
				onCancel={() => cancel(false)}
				onForceCancel={() => cancel(true)}
				now={now}
			/>
		</>
	);
};

export default FoundationBuildPage;
