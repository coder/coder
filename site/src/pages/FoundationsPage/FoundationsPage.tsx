import { useQueries } from "react-query";
import { foundations } from "#/api/queries/foundations";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import { FoundationsPageView } from "./FoundationsPageView";
import { mergeFoundationLists } from "./foundationLists";

/** The list of the foundations of every organization of the user. */
const FoundationsPage: React.FC = () => {
	const { organizations, showOrganizations } = useDashboard();
	const { permissions } = useAuthenticated();
	const listQueries = useQueries({
		queries: organizations.map((organization) =>
			foundations(organization.name),
		),
	});
	const { rows, errors, isLoading } = mergeFoundationLists(
		organizations,
		listQueries,
	);

	return (
		<>
			<title>{pageTitle("Foundations")}</title>
			<FoundationsPageView
				rows={rows}
				errors={errors}
				isLoading={isLoading}
				showOrganizations={showOrganizations}
				canCreateFoundation={permissions.createAnyFoundation}
				now={new Date()}
			/>
		</>
	);
};

export default FoundationsPage;
