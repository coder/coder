import { useInfiniteQuery } from "react-query";
import { infiniteFoundationBuilds } from "#/api/queries/foundations";
import { useFoundationLayoutContext } from "#/pages/FoundationPage/FoundationLayout";
import { pageTitle } from "#/utils/page";
import { FoundationBuildsPageView } from "./FoundationBuildsPageView";

type FoundationBuildsPageProps = {
	now?: Date;
};

const FoundationBuildsPage: React.FC<FoundationBuildsPageProps> = ({
	now = new Date(),
}) => {
	const { foundation, organizationName, foundationName } =
		useFoundationLayoutContext();
	const buildsQuery = useInfiniteQuery(
		infiniteFoundationBuilds(organizationName, foundationName),
	);

	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Builds")}
			</title>
			<FoundationBuildsPageView
				organizationName={organizationName}
				foundationName={foundationName}
				builds={buildsQuery.data?.pages.flat()}
				error={buildsQuery.error}
				hasNextPage={buildsQuery.hasNextPage}
				isFetchingNextPage={buildsQuery.isFetchingNextPage}
				onLoadMore={() => buildsQuery.fetchNextPage()}
				now={now}
			/>
		</>
	);
};

export default FoundationBuildsPage;
