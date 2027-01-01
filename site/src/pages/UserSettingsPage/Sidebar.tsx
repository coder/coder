import type { MobileSettingsBreadcrumbMenuItem } from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import {
	Sidebar as BaseSidebar,
	SettingsSidebarNavItem,
} from "#/components/Sidebar/Sidebar";
import { useDashboard } from "#/modules/dashboard/useDashboard";

/** Returns user settings links using the sidebar's feature gates. */
export const getUserSettingsNavigationItems = (
	showOAuth2Page: boolean,
	showSchedulePage: boolean,
): MobileSettingsBreadcrumbMenuItem[] => [
	{ label: "Account", to: "/settings/account" },
	{ label: "Appearance", to: "/settings/appearance" },
	{ label: "External authentication", to: "/settings/external-auth" },
	...(showOAuth2Page
		? [{ label: "OAuth2 applications", to: "/settings/oauth2-provider" }]
		: []),
	{ label: "Workspace schedule", to: "/settings/workspace-schedule" },
	...(showSchedulePage
		? [{ label: "Quiet hours", to: "/settings/schedule" }]
		: []),
	{ label: "Security", to: "/settings/security" },
	{ label: "SSH keys", to: "/settings/ssh-keys" },
	{ label: "Tokens", to: "/settings/tokens" },
	{ label: "Secrets", to: "/settings/secrets" },
	{ label: "Notifications", to: "/settings/notifications" },
];

/** Displays the desktop navigation for user settings. */
export const Sidebar: React.FC = () => {
	const { entitlements, buildInfo } = useDashboard();
	const items = getUserSettingsNavigationItems(
		buildInfo.oauth2_provider,
		entitlements.features.advanced_template_scheduling.enabled,
	);

	return (
		<BaseSidebar>
			<div className="flex flex-col gap-1">
				{items.map((item) => (
					<SettingsSidebarNavItem href={item.to} key={item.label}>
						{item.label}
					</SettingsSidebarNavItem>
				))}
			</div>
		</BaseSidebar>
	);
};
