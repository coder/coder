import { useQuery } from "react-query";
import { useSearchParams } from "react-router";
import { provisionerJobs } from "#/api/queries/organizations";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { useOrganizationSettings } from "#/modules/management/OrganizationSettingsLayout";
import { isFoundationsExperimentOn } from "#/modules/permissions/foundations";
import OrganizationProvisionerJobsPageView from "./OrganizationProvisionerJobsPageView";

const OrganizationProvisionerJobsPage: React.FC = () => {
	const { organization, organizationPermissions } = useOrganizationSettings();
	const { experiments } = useDashboard();
	const [searchParams, setSearchParams] = useSearchParams();
	const filter = {
		status: searchParams.get("status") ?? "",
		ids: searchParams.get("ids") ?? "",
	};
	const {
		data: jobs,
		isLoadingError,
		refetch,
	} = useQuery({
		...provisionerJobs(organization?.id ?? "", {
			...filter,
			limit: 100,
		}),
		enabled: organization !== undefined,
	});

	return (
		<OrganizationProvisionerJobsPageView
			jobs={jobs}
			filter={filter}
			organization={organization}
			error={isLoadingError}
			onRetry={refetch}
			onFilterChange={setSearchParams}
			showFoundationLinks={
				isFoundationsExperimentOn(experiments) &&
				Boolean(organizationPermissions?.viewFoundations)
			}
		/>
	);
};

export default OrganizationProvisionerJobsPage;
