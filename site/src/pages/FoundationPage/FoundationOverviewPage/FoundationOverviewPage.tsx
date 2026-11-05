import { useQuery } from "react-query";
import {
	foundationImpact,
	foundationOutputSnapshots,
} from "#/api/queries/foundations";
import { provisionerDaemons } from "#/api/queries/organizations";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { foundationJobTags } from "#/modules/foundations/provisionerWarnings";
import { pageTitle } from "#/utils/page";
import { useFoundationLayoutContext } from "../FoundationLayout";
import { FoundationOverviewPageView } from "./FoundationOverviewPageView";

const FoundationOverviewPage: React.FC = () => {
	const { foundation, organizationName, permissions } =
		useFoundationLayoutContext();
	const { showOrganizations } = useDashboard();
	// Impact needs a version to assess. A foundation without one was never
	// applied, so no workspace can depend on it yet.
	const hasVersion = Boolean(foundation.latest_version_id);
	const impactQuery = useQuery({
		...foundationImpact(foundation.id, "apply"),
		enabled: hasVersion,
	});
	const outputSnapshotsQuery = useQuery(
		foundationOutputSnapshots(foundation.id),
	);
	// The server matches daemon tags the same way job acquisition does.
	const daemonsQuery = useQuery({
		...provisionerDaemons(foundation.organization_id, {
			tags: JSON.stringify(foundationJobTags(foundation.provisioner_tags)),
		}),
		enabled: permissions.viewProvisionerDaemons,
	});

	let reconcileCommand = `coder exp foundations reconcile ${foundation.name}`;
	if (showOrganizations) {
		reconcileCommand += ` --org ${organizationName}`;
	}

	return (
		<>
			<title>
				{pageTitle(foundation.display_name || foundation.name, "Foundation")}
			</title>
			<FoundationOverviewPageView
				foundation={foundation}
				organizationName={organizationName}
				reconcileCommand={reconcileCommand}
				impactTemplates={hasVersion ? impactQuery.data?.templates : []}
				impactError={impactQuery.data ? undefined : impactQuery.error}
				outputSnapshots={outputSnapshotsQuery.data}
				outputSnapshotsError={
					outputSnapshotsQuery.data ? undefined : outputSnapshotsQuery.error
				}
				provisionerDaemons={daemonsQuery.data}
				provisionerDaemonsError={
					daemonsQuery.data ? undefined : daemonsQuery.error
				}
			/>
		</>
	);
};

export default FoundationOverviewPage;
