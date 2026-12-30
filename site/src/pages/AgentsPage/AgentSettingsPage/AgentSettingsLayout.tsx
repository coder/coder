import { useQuery } from "react-query";
import { Outlet, useLocation } from "react-router";
import {
	userChatPersonalModelOverrides,
	userChatProviderConfigs,
} from "#/api/queries/chats";
import { MobileSettingsBreadcrumb } from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import {
	getDefaultOrganizationId,
	useDashboard,
} from "#/modules/dashboard/useDashboard";
import { canAccessCoderAgentsSettings } from "#/modules/permissions";
import { AgentPageHeader } from "../components/AgentPageHeader";
import { getAgentSettingsNavigationItems } from "../components/ChatsSidebar/settings/SettingsPanel";

const AgentSettingsLayout: React.FC = () => {
	const location = useLocation();
	const section = location.pathname.match(/\/agents\/settings\/(.+)/)?.[1];
	const { permissions } = useAuthenticated();
	const { organizations } = useDashboard();
	const isAdmin = permissions.editDeploymentConfig;
	const personalOverridesOrganizationId =
		getDefaultOrganizationId(organizations) ?? organizations[0]?.id ?? "";
	const personalModelOverridesQuery = useQuery(
		userChatPersonalModelOverrides(personalOverridesOrganizationId),
	);
	const providerConfigsQuery = useQuery({
		...userChatProviderConfigs(),
		enabled: !isAdmin,
	});
	const navigationItems = getAgentSettingsNavigationItems({
		settingsSection: section,
		showApiKeysItem:
			isAdmin ||
			section === "api-keys" ||
			Boolean(providerConfigsQuery.data?.length),
		isPersonalModelOverridesEnabled:
			personalModelOverridesQuery.data?.enabled ?? false,
		canManageAgentSettings: canAccessCoderAgentsSettings(permissions),
		state: location.state,
	});
	const mobileItems = navigationItems.map((item) => {
		const TrailingIcon = item.trailingIcon;
		return {
			label: item.label,
			to: item.to,
			current: item.active,
			state: item.state,
			trailingIcon: TrailingIcon ? (
				<TrailingIcon className="size-4 shrink-0" />
			) : undefined,
		};
	});
	const currentPage = navigationItems.find((item) => item.active);

	return (
		<ScrollArea className="min-h-0 flex-1" viewportClassName="[&>div]:block!">
			<AgentPageHeader />
			<MobileSettingsBreadcrumb
				className="sm:hidden"
				items={[
					{ label: "Settings" },
					{
						label: currentPage?.label ?? "General",
						current: true,
						menu: mobileItems,
					},
				]}
			/>
			<div className="p-4 pt-8">
				<div className="mx-auto w-full max-w-3xl">
					<Outlet />
				</div>
			</div>
		</ScrollArea>
	);
};

export default AgentSettingsLayout;
