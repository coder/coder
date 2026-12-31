import { useQuery } from "react-query";
import { useSearchParams } from "react-router";
import { organizationsPermissions } from "#/api/queries/organizations";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { OrganizationSettingsSection } from "#/pages/AISettingsPage/components/OrganizationSettingsSection";
import {
	modelOrganizationSearchParam,
	selectModelOrganization,
} from "#/pages/AISettingsPage/ModelsPage/organizationModels";
import { pageTitle } from "#/utils/page";
import { manageableMCPEventsOrganizations } from "./manageableMCPEventsOrganizations";
import { RecordedMCPEventsSetting } from "./RecordedMCPEventsSetting";

const MCPEventsPage: React.FC = () => {
	const { experiments, organizations } = useDashboard();
	const [searchParams, setSearchParams] = useSearchParams();
	const organizationPermissionsQuery = useQuery(
		organizationsPermissions(
			organizations.map((organization) => organization.id),
		),
	);
	const manageableOrganizations = manageableMCPEventsOrganizations(
		organizations,
		organizationPermissionsQuery.data,
	);
	const { organization, requestedOrganizationDenied } = selectModelOrganization(
		manageableOrganizations,
		searchParams.get(modelOrganizationSearchParam),
	);

	return (
		<RequirePermission
			isFeatureVisible={
				experiments.includes("mcp-server-producer-events") &&
				(manageableOrganizations.length > 0 ||
					organizationPermissionsQuery.isLoading ||
					organizationPermissionsQuery.isError)
			}
		>
			<title>{pageTitle("MCP events", "AI settings")}</title>
			<div className="flex max-w-4xl flex-col gap-10">
				<SettingsHeader>
					<SettingsHeaderTitle>MCP events</SettingsHeaderTitle>
					<SettingsHeaderDescription>
						Choose the events that the Coder MCP server records, so that
						automations and MCP clients can react to them.
					</SettingsHeaderDescription>
				</SettingsHeader>
				{organizationPermissionsQuery.isError && (
					<ErrorAlert error={organizationPermissionsQuery.error} />
				)}
				{organizationPermissionsQuery.isLoading && <Loader />}
				{organization && (
					<OrganizationSettingsSection
						title="Recorded events"
						description="An event is recorded only when this organization records its type and the owner of the workspace or chat turned that type on in their Coder Agents settings. Event types start off, including types added later."
						organization={organization}
						organizations={manageableOrganizations}
						onSelectOrganization={(selected) => {
							setSearchParams((params) => {
								const next = new URLSearchParams(params);
								next.set(modelOrganizationSearchParam, selected.name);
								return next;
							});
						}}
						requestedOrganizationDenied={requestedOrganizationDenied}
					>
						<RecordedMCPEventsSetting
							key={organization.id}
							organizationId={organization.id}
						/>
					</OrganizationSettingsSection>
				)}
			</div>
		</RequirePermission>
	);
};

export default MCPEventsPage;
