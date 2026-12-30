import { Navigate } from "react-router";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import { useAISettingsQueries } from "#/modules/management/AISettingsSidebar";
import { canAccessAnyChatModelConfig } from "#/modules/permissions";
import { canViewAISpend } from "./AISpendPage/spendAccess";

export const AISettingsIndexRedirect = () => {
	const {
		permissions,
		entitlements,
		accessibleOrgsQuery,
		organizationMCPSharing,
		spendOrganizationsQuery,
	} = useAISettingsQueries();

	if (permissions.viewAnyAIProviderConfig) {
		return <Navigate to="/ai/settings/providers" replace />;
	}

	if (permissions.viewAIGatewayKeys) {
		return <Navigate to="/ai/settings/gateway-keys" replace />;
	}

	if (canAccessAnyChatModelConfig({ ...permissions })) {
		return <Navigate to="/ai/settings/models" replace />;
	}

	if (
		permissions.viewAnyMCPServerConfigs ||
		permissions.updateAnyMCPServerConfig ||
		permissions.deleteAnyMCPServerConfig
	) {
		return <Navigate to="/ai/settings/mcp-servers" replace />;
	}

	if (permissions.createAnyMCPServerConfig) {
		return <Navigate to="/ai/settings/mcp-servers/add" replace />;
	}

	if (permissions.updateAnyTemplate) {
		return <Navigate to="/ai/settings/templates" replace />;
	}

	if (permissions.viewAnyOrganizationSkills) {
		return <Navigate to="/ai/settings/skills" replace />;
	}

	if (accessibleOrgsQuery.isLoading) {
		return <Loader fullscreen />;
	}

	if (accessibleOrgsQuery.error !== null) {
		return <ErrorAlert error={accessibleOrgsQuery.error} />;
	}

	if (accessibleOrgsQuery.organizations.length > 0) {
		return <Navigate to="/ai/settings/models" replace />;
	}

	if (organizationMCPSharing.isLoading) {
		return <Loader fullscreen />;
	}

	if (organizationMCPSharing.error !== null) {
		return <ErrorAlert error={organizationMCPSharing.error} />;
	}

	if (organizationMCPSharing.canShare) {
		return <Navigate to="/ai/settings/mcp-servers" replace />;
	}

	if (permissions.editDeploymentConfig) {
		return <Navigate to="/ai/settings/coder-agents" replace />;
	}

	if (spendOrganizationsQuery.isLoading) {
		return <Loader fullscreen />;
	}

	if (spendOrganizationsQuery.error !== null) {
		return <ErrorAlert error={spendOrganizationsQuery.error} />;
	}

	if (canViewAISpend(entitlements, spendOrganizationsQuery.data)) {
		return <Navigate to="/ai/settings/spend" replace />;
	}

	return <Navigate to="/ai/settings/providers" replace />;
};
