import { ArrowUpRightIcon } from "lucide-react";
import type { BuildInfoResponse } from "#/api/typesGenerated";
import type { MobileSettingsBreadcrumbMenuItem } from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import { PREMIUM_PAGE_PATH } from "#/components/Paywall/Paywall";
import {
	Sidebar as BaseSidebar,
	SettingsSidebarNavItem as SidebarNavItem,
} from "#/components/Sidebar/Sidebar";
import type { Permissions } from "#/modules/permissions";

type DeploymentSidebarViewProps = {
	/** Site-wide permissions. */
	permissions: Permissions;
	showOrganizations: boolean;
	hidePremiumTab: boolean;
	buildInfo: BuildInfoResponse;
};

const getDeploymentGeneralNavigationItems = (
	permissions: Permissions,
	buildInfo: BuildInfoResponse,
): MobileSettingsBreadcrumbMenuItem[] => [
	...(permissions.viewDeploymentConfig
		? [{ label: "Overview", to: "/deployment/overview" }]
		: []),
	...(permissions.viewAllLicenses
		? [{ label: "Licenses", to: "/deployment/licenses" }]
		: []),
	...(permissions.editDeploymentConfig
		? [{ label: "Appearance", to: "/deployment/appearance" }]
		: []),
	...(permissions.viewDeploymentConfig
		? [
				{ label: "User authentication", to: "/deployment/userauth" },
				{ label: "External authentication", to: "/deployment/external-auth" },
			]
		: []),
	...(permissions.viewDeploymentConfig && buildInfo.oauth2_provider
		? [{ label: "OAuth2 applications", to: "/deployment/oauth2-provider/apps" }]
		: []),
];

const getDeploymentInfrastructureNavigationItems = (
	permissions: Permissions,
): MobileSettingsBreadcrumbMenuItem[] => [
	...(permissions.viewDeploymentConfig
		? [{ label: "Network", to: "/deployment/network" }]
		: []),
	...(permissions.readWorkspaceProxies
		? [{ label: "Workspace proxies", to: "/deployment/workspace-proxies" }]
		: []),
	...(permissions.viewDeploymentConfig
		? [
				{ label: "Security", to: "/deployment/security" },
				{ label: "Observability", to: "/deployment/observability" },
			]
		: []),
];

const getDeploymentOrganizationNavigationItems = (
	permissions: Permissions,
	showOrganizations: boolean,
): MobileSettingsBreadcrumbMenuItem[] => [
	...(permissions.viewAllUsers
		? [{ label: "Users", to: "/deployment/users" }]
		: []),
	...(permissions.viewAnyGroup
		? [
				{
					label: "Groups",
					to: "/deployment/groups",
					trailingIcon: showOrganizations ? (
						<>
							<ArrowUpRightIcon aria-hidden="true" size={16} />
							<span className="sr-only">(opens organization settings)</span>
						</>
					) : undefined,
				},
			]
		: []),
	...(permissions.viewOrganizationIDPSyncSettings
		? [{ label: "IdP organization sync", to: "/deployment/idp-org-sync" }]
		: []),
	...(permissions.viewNotificationTemplate
		? [{ label: "Notifications", to: "/deployment/notifications" }]
		: []),
];

/** Returns deployment settings links using the sidebar's permission gates. */
export const getDeploymentSettingsNavigationItems = ({
	permissions,
	showOrganizations,
	hidePremiumTab,
	buildInfo,
}: DeploymentSidebarViewProps): MobileSettingsBreadcrumbMenuItem[] => [
	...getDeploymentGeneralNavigationItems(permissions, buildInfo),
	...getDeploymentInfrastructureNavigationItems(permissions),
	...getDeploymentOrganizationNavigationItems(permissions, showOrganizations),
	...(!hidePremiumTab
		? [{ label: "Trial upgrade", to: PREMIUM_PAGE_PATH }]
		: []),
];

/**
 * Displays navigation for deployment settings. If active, highlight the main
 * menu heading.
 */
export const DeploymentSidebarView: React.FC<DeploymentSidebarViewProps> = (
	props,
) => {
	return (
		<BaseSidebar>
			<div className="flex flex-col gap-1">
				{getDeploymentSettingsNavigationItems(props).map((item) => {
					if (item.label === "Groups") {
						return (
							<SidebarNavItem href={item.to} key={item.label}>
								<div className="flex items-center gap-1">
									{item.label}
									{item.trailingIcon}
								</div>
							</SidebarNavItem>
						);
					}
					if (item.label === "Notifications") {
						return (
							<SidebarNavItem href={item.to} key={item.label}>
								<div className="flex items-center gap-2">
									<span>{item.label}</span>
								</div>
							</SidebarNavItem>
						);
					}
					return (
						<SidebarNavItem href={item.to} key={item.label}>
							{item.label}
						</SidebarNavItem>
					);
				})}
			</div>
		</BaseSidebar>
	);
};
