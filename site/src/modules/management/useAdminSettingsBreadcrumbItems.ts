import type { MobileSettingsBreadcrumbMenuItem } from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { useFeatureVisibility } from "#/modules/dashboard/useFeatureVisibility";
import {
	canAccessSiteWideAISettings,
	canViewDeploymentSettings,
} from "#/modules/permissions";
import {
	type AdminSettingsPermissions,
	canViewAdminSettings,
} from "../dashboard/Navbar/AdminSettings";
import { useCanViewOrganizationAISettings } from "../dashboard/Navbar/useCanViewOrganizationAISettings";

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
	const { canViewOrganizationSettings } = useDashboard();
	const featureVisibility = useFeatureVisibility();
	const hasSiteWideAISettingsPermission =
		canAccessSiteWideAISettings(permissions);
	const canViewOrganizationAISettings = useCanViewOrganizationAISettings(
		!hasSiteWideAISettingsPermission,
	);
	const permissionsForAdminSettings: AdminSettingsPermissions = {
		canViewDeployment: canViewDeploymentSettings(permissions),
		canViewOrganizations: canViewOrganizationSettings,
		canViewAISettings:
			hasSiteWideAISettingsPermission || canViewOrganizationAISettings,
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
