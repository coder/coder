import { useQuery } from "react-query";
import { aiSpendOrganizations } from "#/api/queries/aiBridge";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { canViewAISpend } from "#/pages/AISettingsPage/AISpendPage/spendAccess";
import { readableInstructionsOrganizations } from "#/pages/AISettingsPage/InstructionsPage/readableInstructionsOrganizations";
import { useCanShareOrganizationMCPServers } from "#/pages/AISettingsPage/MCPServersPage/organizationSharing";
import {
	useAccessibleModelOrganizations,
	useModelsPageOrganizations,
} from "#/pages/AISettingsPage/ModelsPage/organizationModels";
import { readableSkillsOrganizations } from "#/pages/AISettingsPage/SkillsPage/readableSkillsOrganizations";

type AISettingsQueriesOptions = {
	spendForDeploymentAdmins?: boolean;
};

/** Runs the queries used by AI settings navigation surfaces. */
export const useAISettingsQueries = ({
	spendForDeploymentAdmins = false,
}: AISettingsQueriesOptions = {}) => {
	const { permissions } = useAuthenticated();
	const { entitlements, organizations } = useDashboard();
	const accessibleOrgsQuery = useModelsPageOrganizations();
	// The Coder Agents page lists only organizations with Coder Agents access.
	const coderAgentsOrgsQuery = useAccessibleModelOrganizations(organizations);
	const organizationMCPSharing = useCanShareOrganizationMCPServers(
		organizations,
		{ enabled: !permissions.editDeploymentConfig },
	);
	const spendOrganizationsQuery = useQuery({
		...aiSpendOrganizations(organizations),
		enabled:
			entitlements.features.aibridge.enabled &&
			(spendForDeploymentAdmins || !permissions.editDeploymentConfig),
	});

	return {
		permissions,
		entitlements,
		organizations,
		accessibleOrgsQuery,
		coderAgentsOrgsQuery,
		organizationMCPSharing,
		spendOrganizationsQuery,
	};
};

/** Returns the data used by the AI settings sidebar and mobile navigation. */
export const useAISettingsSidebarProps = () => {
	const {
		permissions,
		entitlements,
		organizations,
		accessibleOrgsQuery,
		coderAgentsOrgsQuery,
		organizationMCPSharing,
		spendOrganizationsQuery,
	} = useAISettingsQueries({ spendForDeploymentAdmins: true });
	const isLoading = [
		accessibleOrgsQuery,
		organizationMCPSharing,
		spendOrganizationsQuery,
	].some((query) => query.isLoading);

	return {
		isLoading,
		permissions,
		canViewAISpend: canViewAISpend(entitlements, spendOrganizationsQuery.data),
		canAccessOrganizationModels:
			(accessibleOrgsQuery.organizations.length ?? 0) > 0,
		canAccessCoderAgents: coderAgentsOrgsQuery.organizations.length > 0,
		canShareOrganizationMCPServers: organizationMCPSharing.canShare,
		canViewOrganizationInstructions:
			readableInstructionsOrganizations(
				organizations,
				accessibleOrgsQuery.permissionsByOrganization,
			).length > 0,
		skillOrganizations: readableSkillsOrganizations(
			organizations,
			accessibleOrgsQuery.permissionsByOrganization,
		),
	};
};
