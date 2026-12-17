import { useQuery, useQueryClient } from "react-query";
import {
	foundationBuild,
	foundationVersion,
	overviewFoundationBuilds,
} from "#/api/queries/foundations";
import { latestFoundationVersionId } from "#/modules/foundations/foundationVersions";
import { useFoundationLayoutContext } from "#/pages/FoundationPage/FoundationLayout";
import { pageTitle } from "#/utils/page";
import { FoundationOverviewPageView } from "./FoundationOverviewPageView";
import {
	overviewBanners,
	planToReview,
	unappliedVersionPlanState,
} from "./overview";

type FoundationOverviewPageProps = {
	now?: Date;
};

/** The Overview tab of a foundation. */
const FoundationOverviewPage: React.FC<FoundationOverviewPageProps> = ({
	now = new Date(),
}) => {
	const queryClient = useQueryClient();
	const { foundation, organizationName, foundationName } =
		useFoundationLayoutContext();

	const appliedBuildQuery = useQuery({
		...foundationBuild(
			queryClient,
			organizationName,
			foundationName,
			foundation.applied_build_id ?? "",
		),
		enabled: Boolean(foundation.applied_build_id),
	});
	const inProgressBuildQuery = useQuery({
		...foundationBuild(
			queryClient,
			organizationName,
			foundationName,
			foundation.in_progress_build_id ?? "",
		),
		enabled: Boolean(foundation.in_progress_build_id),
	});
	const latestVersionId = latestFoundationVersionId(foundation);
	const latestVersionQuery = useQuery({
		...foundationVersion(
			organizationName,
			foundationName,
			latestVersionId ?? "",
		),
		enabled: Boolean(latestVersionId),
	});
	const buildsQuery = useQuery(
		overviewFoundationBuilds(queryClient, organizationName, foundationName),
	);

	const banners = overviewBanners(foundation, appliedBuildQuery.data);
	const showsUnappliedVersion = banners.some(
		(banner) => banner.type === "unappliedVersion",
	);
	const candidatePlan =
		showsUnappliedVersion && buildsQuery.data
			? planToReview(foundation, buildsQuery.data)
			: undefined;
	const planQuery = useQuery({
		...foundationBuild(
			queryClient,
			organizationName,
			foundationName,
			candidatePlan?.id ?? "",
		),
		enabled: Boolean(candidatePlan),
	});

	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Overview")}
			</title>
			<FoundationOverviewPageView
				foundation={foundation}
				organizationName={organizationName}
				banners={banners}
				appliedBuild={appliedBuildQuery}
				latestVersion={latestVersionQuery}
				inProgressBuild={inProgressBuildQuery}
				builds={buildsQuery}
				planState={unappliedVersionPlanState({
					builds: buildsQuery,
					candidate: candidatePlan,
					plan: planQuery,
				})}
				planError={planQuery.error}
				now={now}
			/>
		</>
	);
};

export default FoundationOverviewPage;
