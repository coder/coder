import { useQuery } from "react-query";
import { aiSpendOrganizations } from "#/api/queries/aiBridge";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { canViewAISpend } from "#/pages/AISettingsPage/AISpendPage/spendAccess";
import { useCanShareOrganizationMCPServers } from "#/pages/AISettingsPage/MCPServersPage/organizationSharing";
import { useCanReadAnyOrganizationAIModels } from "#/pages/AISettingsPage/ModelsPage/organizationModels";

/**
 * Says whether organization-level access opens AI settings to the user. It
 * skips its queries when `enabled` is false.
 */
export const useCanViewOrganizationAISettings = (enabled: boolean): boolean => {
	const { entitlements, organizations } = useDashboard();
	const organizationMCPSharing = useCanShareOrganizationMCPServers(
		organizations,
		{ enabled },
	);
	const spendOrganizationsQuery = useQuery({
		...aiSpendOrganizations(organizations),
		enabled: entitlements.features.aibridge.enabled && enabled,
	});
	const canReadAIModels = useCanReadAnyOrganizationAIModels(enabled);
	return (
		organizationMCPSharing.canShare ||
		canReadAIModels ||
		canViewAISpend(entitlements, spendOrganizationsQuery.data)
	);
};
