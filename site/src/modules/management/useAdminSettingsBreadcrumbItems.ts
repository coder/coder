import { useQuery } from "react-query";
import { aiSpendOrganizations } from "#/api/queries/aiBridge";
import type { MobileSettingsBreadcrumbMenuItem } from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import {
	canAccessAnyChatModelConfig,
	canViewDeploymentSettings,
} from "#/modules/permissions";
import { canViewAISpend } from "#/pages/AISettingsPage/AISpendPage/spendAccess";
import { useCanShareOrganizationMCPServers } from "#/pages/AISettingsPage/MCPServersPage/organizationSharing";
import {
	type AdminSettingsPermissions,
	canViewAdminSettings,
} from "../dashboard/Navbar/AdminSettings";

/**
 * Builds the Admin settings menu with the same visibility gates as the navbar.
 */
export const useAdminSettingsBreadcrumbItems = (
	currentItem: string,
): readonly MobileSettingsBreadcrumbMenuItem[] => {
	const { permissions } = useAuthenticated();
	const { canViewOrganizationSettings, entitlements, organizations } =
		useDashboard();
	const featureVisibility = useFeatureVisibility();
	const canAccessAnyModel = canAccessAnyChatModelConfig(permissions);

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
	const organizationMCPSharing = useCanShareOrganizationMCPServers(
		organizations,
		{ enabled: !canViewSiteWideAISettings },
	);
	const spendOrganizationsQuery = useQuery({
		...aiSpendOrganizations(organizations),
		enabled:
			entitlements.features.aibridge.enabled && !canViewSiteWideAISettings,
	});
	const permissionsForAdminSettings: AdminSettingsPermissions = {
		canViewDeployment: canViewDeploymentSettings(permissions),
		canViewOrganizations: canViewOrganizationSettings,
		canViewAISettings:
			canViewSiteWideAISettings ||
			organizationMCPSharing.canShare ||
			canViewAISpend(entitlements, spendOrganizationsQuery.data),
		canViewAuditLog: featureVisibility.audit_log && permissions.viewAnyAuditLog,
		canViewConnectionLog:
			featureVisibility.connection_log && permissions.viewAnyConnectionLog,
		canViewAIBridge:
			featureVisibility.aibridge && permissions.viewAnyAIBridgeInterception,
		canViewHealth: permissions.viewDebugInfo,
	};
	const items: MobileSettingsBreadcrumbMenuItem[] = [
		{
			label: "Deployment",
			to: "/deployment",
			current: currentItem === "Deployment",
		},
		{
			label: "Organizations",
			to: "/organizations",
			current: currentItem === "Organizations",
		},
		{
			label: "AI",
			to: "/ai/settings",
			current: currentItem === "AI",
		},
		{
			label: "Audit logs",
			to: "/audit",
			current: currentItem === "Audit logs",
		},
		{
			label: "Connection logs",
			to: "/connectionlog",
			current: currentItem === "Connection logs",
		},
		{
			label: "AI sessions",
			to: "/ai-gateway/sessions",
			current: currentItem === "AI sessions",
		},
		{
			label: "Healthcheck",
			to: "/health",
			current: currentItem === "Healthcheck",
		},
	];
	const visibleItems = items.filter((item) => {
		switch (item.label) {
			case "Deployment":
				return permissionsForAdminSettings.canViewDeployment;
			case "Organizations":
				return permissionsForAdminSettings.canViewOrganizations;
			case "AI":
				return permissionsForAdminSettings.canViewAISettings;
			case "Audit logs":
				return permissionsForAdminSettings.canViewAuditLog;
			case "Connection logs":
				return permissionsForAdminSettings.canViewConnectionLog;
			case "AI sessions":
				return permissionsForAdminSettings.canViewAIBridge;
			case "Healthcheck":
				return permissionsForAdminSettings.canViewHealth;
		}
	});

	return canViewAdminSettings(permissionsForAdminSettings) ? visibleItems : [];
};
