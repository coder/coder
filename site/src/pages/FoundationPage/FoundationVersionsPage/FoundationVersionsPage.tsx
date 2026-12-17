import { useInfiniteQuery, useQuery, useQueryClient } from "react-query";
import { foundationBuild, foundationVersions } from "#/api/queries/foundations";
import {
	canStartFoundationDestroyPlan,
	canStartFoundationPlan,
} from "#/modules/foundations/foundationState";
import { latestFoundationVersionId } from "#/modules/foundations/foundationVersions";
import { useStartFoundationPlan } from "#/modules/foundations/useStartFoundationPlan";
import { linkToFoundation } from "#/modules/navigation";
import { useFoundationLayoutContext } from "#/pages/FoundationPage/FoundationLayout";
import { pageTitle } from "#/utils/page";
import { FoundationVersionsPageView } from "./FoundationVersionsPageView";

type FoundationVersionsPageProps = {
	now?: Date;
};

/** The Versions tab: the foundation's versions, with a Plan of each. */
const FoundationVersionsPage: React.FC<FoundationVersionsPageProps> = ({
	now = new Date(),
}) => {
	const queryClient = useQueryClient();
	const { foundation, organizationName, foundationName, permissions } =
		useFoundationLayoutContext();
	const { startPlan, isPlanning } = useStartFoundationPlan(
		organizationName,
		foundationName,
	);
	const versionsQuery = useInfiniteQuery(
		foundationVersions(organizationName, foundationName),
	);
	const appliedBuildQuery = useQuery({
		...foundationBuild(
			queryClient,
			organizationName,
			foundationName,
			foundation.applied_build_id ?? "",
		),
		enabled: Boolean(foundation.applied_build_id),
	});
	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Versions")}
			</title>
			<FoundationVersionsPageView
				versions={versionsQuery.data?.pages.flat()}
				error={versionsQuery.error}
				latestVersionId={latestFoundationVersionId(foundation)}
				appliedVersionId={appliedBuildQuery.data?.foundation_version_id}
				appliedBuildError={appliedBuildQuery.error}
				getFilesLink={(version) =>
					`${linkToFoundation(organizationName, foundationName)}/files?version=${version.name}`
				}
				hasMore={versionsQuery.hasNextPage}
				isLoadingMore={versionsQuery.isFetchingNextPage}
				onLoadMore={() => versionsQuery.fetchNextPage()}
				canPlan={canStartFoundationPlan(foundation, permissions)}
				canPlanDestroy={canStartFoundationDestroyPlan(foundation, permissions)}
				isPlanning={isPlanning}
				onPlan={(version) => startPlan("normal", version.id)}
				onPlanDestroy={() => startPlan("destroy")}
				now={now}
			/>
		</>
	);
};

export default FoundationVersionsPage;
