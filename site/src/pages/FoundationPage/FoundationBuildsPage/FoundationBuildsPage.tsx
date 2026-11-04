import { useQuery } from "react-query";
import { foundationBuilds } from "#/api/queries/foundations";
import {
	foundationBuildRefetchInterval,
	isFoundationBuildActive,
} from "#/modules/foundations/builds";
import { pageTitle } from "#/utils/page";
import { useFoundationLayoutContext } from "../FoundationLayout";
import { FoundationBuildsPageView } from "./FoundationBuildsPageView";

const FoundationBuildsPage: React.FC = () => {
	const { foundation, organizationName } = useFoundationLayoutContext();
	const buildsQuery = useQuery({
		...foundationBuilds(foundation.id),
		refetchInterval: ({ state }) =>
			state.data?.some(isFoundationBuildActive)
				? foundationBuildRefetchInterval
				: false,
	});

	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Builds")}
			</title>
			<FoundationBuildsPageView
				foundation={foundation}
				organizationName={organizationName}
				builds={buildsQuery.data}
				error={buildsQuery.error}
			/>
		</>
	);
};

export default FoundationBuildsPage;
