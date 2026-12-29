import { useQuery } from "react-query";
import { aiSpendOrganizations } from "#/api/queries/aiBridge";
import type { MobileSettingsBreadcrumbMenuItem } from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import {
	canAccessSiteWideAISettings,
	canViewDeploymentSettings,
} from "#/modules/permissions";
import { canViewAISpend } from "#/pages/AISettingsPage/AISpendPage/spendAccess";
import { useCanShareOrganizationMCPServers } from "#/pages/AISettingsPage/MCPServersPage/organizationSharing";
import {
	type AdminSettingsPermissions,
	canViewAdminSettings,
} from "../dashboard/Navbar/AdminSettings";

const getVisibleAdminSettingsBreadcrumbItems = (
	permissions: AdminSettingsPermissions,
	currentItem: "Deployment" | "Organizations" | "AI",
): readonly MobileSettingsBreadcrumbMenuItem[] => {
	if (!canViewAdminSettings(permissions)) {
		return [];
	}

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
		{ label: "Audit logs", to: "/audit" },
		{ label: "Connection logs", to: "/connectionlog" },
		{ label: "AI sessions", to: "/ai-gateway/sessions" },
		{ label: "Healthcheck", to: "/health" },
	];

	return items.filter((item) => {
		switch (item.label) {
			case "Deployment":
				return permissions.canViewDeployment;
			case "Organizations":
				return permissions.canViewOrganizations;
			case "AI":
				return permissions.canViewAISettings;
			case "Audit logs":
				return permissions.canViewAuditLog;
			case "Connection logs":
				return permissions.canViewConnectionLog;
			case "AI sessions":
				return permissions.canViewAIBridge;
			case "Healthcheck":
				return permissions.canViewHealth;
			default:
				return false;
		}
	});
};

/**
 * Returns the Admin settings items visible under the current permissions.
 */
export const useAdminSettingsBreadcrumbItems = (
	currentItem: "Deployment" | "Organizations" | "AI",
): readonly MobileSettingsBreadcrumbMenuItem[] => {
	const { permissions } = useAuthenticated();
	const { canViewOrganizationSettings, entitlements, organizations } =
		useDashboard();
	const featureVisibility = useFeatureVisibility();
	const hasSiteWideAISettingsPermission =
		canAccessSiteWideAISettings(permissions);
	const organizationMCPSharing = useCanShareOrganizationMCPServers(
		organizations,
		{ enabled: !hasSiteWideAISettingsPermission },
	);
	const spendOrganizationsQuery = useQuery({
		...aiSpendOrganizations(organizations),
		enabled:
			entitlements.features.aibridge.enabled &&
			!hasSiteWideAISettingsPermission,
	});
	const permissionsForAdminSettings: AdminSettingsPermissions = {
		canViewDeployment: canViewDeploymentSettings(permissions),
		canViewOrganizations: canViewOrganizationSettings,
		canViewAISettings:
			hasSiteWideAISettingsPermission ||
			organizationMCPSharing.canShare ||
			canViewAISpend(entitlements, spendOrganizationsQuery.data),
		canViewAuditLog: featureVisibility.audit_log && permissions.viewAnyAuditLog,
		canViewConnectionLog:
			featureVisibility.connection_log && permissions.viewAnyConnectionLog,
		canViewAIBridge:
			featureVisibility.aibridge && permissions.viewAnyAIBridgeInterception,
		canViewHealth: permissions.viewDebugInfo,
	};

	return getVisibleAdminSettingsBreadcrumbItems(
		permissionsForAdminSettings,
		currentItem,
	);
};
