import { useQuery } from "react-query";
import { aiSpendOrganizations } from "#/api/queries/aiBridge";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import AISettingsSidebarView from "#/modules/management/AISettingsSidebarView";
import { canViewAISpend } from "#/pages/AISettingsPage/AISpendPage/spendAccess";
import { readableInstructionsOrganizations } from "#/pages/AISettingsPage/InstructionsPage/readableInstructionsOrganizations";
import { manageableMCPEventsOrganizations } from "#/pages/AISettingsPage/MCPEventsPage/manageableMCPEventsOrganizations";
import { useCanShareOrganizationMCPServers } from "#/pages/AISettingsPage/MCPServersPage/organizationSharing";
import {
	useAccessibleModelOrganizations,
	useModelsPageOrganizations,
} from "#/pages/AISettingsPage/ModelsPage/organizationModels";
import { readableSkillsOrganizations } from "#/pages/AISettingsPage/SkillsPage/readableSkillsOrganizations";

/**
 * A sidebar for AI settings.
 */
export const AISettingsSidebar: React.FC = () => {
	const { permissions } = useAuthenticated();
	const { entitlements, experiments, organizations } = useDashboard();
	const accessibleOrgsQuery = useModelsPageOrganizations();
	// The Coder Agents page lists only organizations with Coder Agents access.
	const coderAgentsOrgsQuery = useAccessibleModelOrganizations(organizations);
	const organizationMCPSharing = useCanShareOrganizationMCPServers(
		organizations,
		{ enabled: !permissions.editDeploymentConfig },
	);
	const spendOrganizationsQuery = useQuery({
		...aiSpendOrganizations(organizations),
		enabled: entitlements.features.aibridge.enabled,
	});

	// Every item shows at once, so the sidebar waits for each query an item
	// depends on.
	const isLoading = [
		accessibleOrgsQuery,
		organizationMCPSharing,
		spendOrganizationsQuery,
	].some((query) => query.isLoading);

	return (
		<AISettingsSidebarView
			isLoading={isLoading}
			permissions={permissions}
			canViewAISpend={canViewAISpend(
				entitlements,
				spendOrganizationsQuery.data,
			)}
			canAccessOrganizationModels={
				(accessibleOrgsQuery.organizations.length ?? 0) > 0
			}
			canAccessCoderAgents={coderAgentsOrgsQuery.organizations.length > 0}
			canShareOrganizationMCPServers={organizationMCPSharing.canShare}
			canViewOrganizationInstructions={
				readableInstructionsOrganizations(
					organizations,
					accessibleOrgsQuery.permissionsByOrganization,
				).length > 0
			}
			skillOrganizations={readableSkillsOrganizations(
				organizations,
				accessibleOrgsQuery.permissionsByOrganization,
			)}
			mcpEventOrganizations={
				experiments.includes("mcp-server-producer-events")
					? manageableMCPEventsOrganizations(
							organizations,
							accessibleOrgsQuery.permissionsByOrganization,
						)
					: []
			}
		/>
	);
};
