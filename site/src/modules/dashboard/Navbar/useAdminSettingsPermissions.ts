import { useQuery } from "react-query";
import { aiSpendOrganizations } from "#/api/queries/aiBridge";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	canAccessAnyChatModelConfig,
	canViewDeploymentSettings,
} from "#/modules/permissions";
import { canViewAISpend } from "#/pages/AISettingsPage/AISpendPage/spendAccess";
import { useCanShareOrganizationMCPServers } from "#/pages/AISettingsPage/MCPServersPage/organizationSharing";
import { useCanReadAnyOrganizationAIModels } from "#/pages/AISettingsPage/ModelsPage/organizationModels";
import { useFeatureVisibility } from "../useFeatureVisibility";
import type { AdminSettingsPermissions } from "./AdminSettings";

/**
 * Says whether organization-level access opens AI settings to the user. It
 * skips its queries when `enabled` is false.
 */
const useCanViewOrganizationAISettings = (enabled: boolean): boolean => {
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

/**
 * Includes feature-visibility and organization-entitlement gates, not only RBAC.
 */
export const useAdminSettingsPermissions = (): AdminSettingsPermissions => {
	const { canViewOrganizationSettings } = useDashboard();
	const { permissions } = useAuthenticated();
	const featureVisibility = useFeatureVisibility();
	const canAccessAnyModel = canAccessAnyChatModelConfig(permissions);

	const canViewDeployment = canViewDeploymentSettings(permissions);
	const canViewOrganizations = canViewOrganizationSettings;
	const canViewHealth = permissions.viewDebugInfo;
	const canViewAuditLog =
		featureVisibility.audit_log && permissions.viewAnyAuditLog;
	const canViewConnectionLog =
		featureVisibility.connection_log && permissions.viewAnyConnectionLog;
	const canViewAIBridge =
		featureVisibility.aibridge && permissions.viewAnyAIBridgeInterception;
	const canViewSiteWideAISettings =
		permissions.viewAnyAIProviderConfig ||
		permissions.viewAIGatewayKeys ||
		permissions.editDeploymentConfig ||
		permissions.viewAnyMCPServerConfigs ||
		permissions.createAnyMCPServerConfig ||
		permissions.updateAnyMCPServerConfig ||
		permissions.deleteAnyMCPServerConfig ||
		permissions.viewAnyOrganizationSkills ||
		permissions.updateAnyTemplate ||
		canAccessAnyModel;
	const canViewOrganizationAISettings = useCanViewOrganizationAISettings(
		!canViewSiteWideAISettings,
	);
	const canViewAISettings =
		canViewSiteWideAISettings || canViewOrganizationAISettings;

	return {
		canViewDeployment,
		canViewOrganizations,
		canViewHealth,
		canViewAuditLog,
		canViewConnectionLog,
		canViewAIBridge,
		canViewAISettings,
	};
};
