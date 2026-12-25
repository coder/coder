import { useQuery } from "react-query";
import { aiSpendOrganizations } from "#/api/queries/aiBridge";
import { buildInfo } from "#/api/queries/buildInfo";
import type { LinkConfig } from "#/api/typesGenerated";
import { useProxy } from "#/contexts/ProxyContext";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useEmbeddedMetadata } from "#/hooks/useEmbeddedMetadata";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	canAccessAnyChatModelConfig,
	canViewDeploymentSettings,
} from "#/modules/permissions";
import { canViewAISpend } from "#/pages/AISettingsPage/AISpendPage/spendAccess";
import { useCanShareOrganizationMCPServers } from "#/pages/AISettingsPage/MCPServersPage/organizationSharing";
import { useCanReadAnyOrganizationAIModels } from "#/pages/AISettingsPage/ModelsPage/organizationModels";
import { useFeatureVisibility } from "../useFeatureVisibility";
import { NavbarView } from "./NavbarView";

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

export const Navbar: React.FC = () => {
	const { metadata } = useEmbeddedMetadata();
	const buildInfoQuery = useQuery(buildInfo(metadata["build-info"]));
	const { appearance, canViewOrganizationSettings } = useDashboard();
	const { user: me, permissions, signOut } = useAuthenticated();
	const featureVisibility = useFeatureVisibility();
	const proxyContextValue = useProxy();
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
	const canCreateChat = permissions.createChat;

	const uniqueLinks = new Map<string, LinkConfig>();
	for (const link of appearance.support_links ?? []) {
		if (!uniqueLinks.has(link.name)) {
			uniqueLinks.set(link.name, link);
		}
	}
	return (
		<NavbarView
			user={me}
			buildInfo={buildInfoQuery.data}
			supportLinks={Array.from(uniqueLinks.values())}
			codernautsEnabled={appearance.codernauts_enabled}
			onSignOut={signOut}
			adminPermissions={{
				canViewDeployment,
				canViewOrganizations,
				canViewAISettings,
				canViewAuditLog,
				canViewConnectionLog,
				canViewAIBridge,
				canViewHealth,
			}}
			canCreateChat={canCreateChat}
			canViewLicenses={permissions.viewAllLicenses}
			proxyContextValue={proxyContextValue}
		/>
	);
};
