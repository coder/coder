import { useQuery } from "react-query";
import { buildInfo } from "#/api/queries/buildInfo";
import type { LinkConfig } from "#/api/typesGenerated";
import { useProxy } from "#/contexts/ProxyContext";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useEmbeddedMetadata } from "#/hooks/useEmbeddedMetadata";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { NavbarView } from "./NavbarView";
import { useAdminSettingsPermissions } from "./useAdminSettingsPermissions";

export const Navbar: React.FC = () => {
	const { metadata } = useEmbeddedMetadata();
	const buildInfoQuery = useQuery(buildInfo(metadata["build-info"]));
	const { appearance, experiments } = useDashboard();
	const { user: me, permissions, signOut } = useAuthenticated();
	const proxyContextValue = useProxy();
	const adminPermissions = useAdminSettingsPermissions();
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
			adminPermissions={adminPermissions}
			canCreateChat={canCreateChat}
			agentsAutomationsEnabled={experiments.includes("chat-automations")}
			canViewLicenses={permissions.viewAllLicenses}
			proxyContextValue={proxyContextValue}
		/>
	);
};
