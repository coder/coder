import { useQueries, useQuery } from "react-query";
import { foundations } from "#/api/queries/foundations";
import { permittedOrganizations } from "#/api/queries/organizations";
import type { Foundation } from "#/api/typesGenerated";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { pageTitle } from "#/utils/page";
import {
	type FoundationListItem,
	FoundationsPageView,
} from "./FoundationsPageView";

const FoundationsPage: React.FC = () => {
	const { permissions } = useAuthenticated();
	const { showOrganizations } = useDashboard();
	const organizationsQuery = useQuery(
		permittedOrganizations({
			object: { resource_type: "foundation" },
			action: "read",
		}),
	);
	const organizations = organizationsQuery.data ?? [];
	const foundationQueries = useQueries({
		queries: organizations.map((organization) =>
			foundations(organization.name),
		),
	});

	const error =
		organizationsQuery.error ??
		foundationQueries.find((query) => query.error)?.error;
	const foundationLists = foundationQueries.map((query) => query.data);
	let items: FoundationListItem[] | undefined;
	if (
		organizationsQuery.data &&
		foundationLists.every((list): list is Foundation[] => list !== undefined)
	) {
		items = organizations.flatMap((organization, index) =>
			foundationLists[index].map((foundation) => ({
				foundation,
				organization,
			})),
		);
	}

	return (
		<>
			<title>{pageTitle("Foundations")}</title>
			<FoundationsPageView
				foundations={items}
				error={error}
				showOrganizations={showOrganizations}
				canCreateFoundations={permissions.createAnyFoundation}
			/>
		</>
	);
};

export default FoundationsPage;
