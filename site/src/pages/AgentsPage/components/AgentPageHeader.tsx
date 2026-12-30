import { cn } from "cn";
import { ArrowLeftIcon } from "lucide-react";
import {
	Link,
	NavLink,
	type To,
	useLocation,
	useOutletContext,
} from "react-router";
import { API } from "#/api/api";
import { Button } from "#/components/Button/Button";
import { ProductLogo } from "#/components/Icons/ProductLogo";
import { useProxy } from "#/contexts/ProxyContext";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { isNavbarLink } from "#/modules/dashboard/Navbar/NavbarView";
import { SectionSwitcher } from "#/modules/dashboard/Navbar/SectionSwitcher";
import { UserDropdown } from "#/modules/dashboard/Navbar/UserDropdown/UserDropdown";
import { useAdminSettingsPermissions } from "#/modules/dashboard/Navbar/useAdminSettingsPermissions";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { NotificationsInbox } from "#/modules/notifications/NotificationsInbox/NotificationsInbox";
import { belowMdViewportMediaQuery } from "#/utils/mobile";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { LeftSidebarToggle } from "./ChatsSidebar/LeftSidebarToggle";
import { normalizeLocationSearch } from "./ChatsSidebar/locationSearch";
import { StartNewChatButton } from "./StartNewChatButton";

type AgentPageHeaderProps = {
	children?: React.ReactNode;
	/** Shows a mobile back link instead of the logo and section switcher. */
	mobileBack?: { to: To; label: string; alignWithChatTopBar?: boolean };
	/** Adds a centered mobile title and hides the mobile action row. */
	mobileTitle?: string;
	/** Hides the mobile action row for a page that fills it. */
	hideMobileActions?: boolean;
	/** Overlays the page instead of taking its own row. */
	floating?: boolean;
};

export const AgentPageHeader: React.FC<AgentPageHeaderProps> = ({
	children,
	mobileBack,
	mobileTitle,
	hideMobileActions = false,
	floating = false,
}) => {
	const { isSidebarCollapsed, onExpandSidebar, onNewChatPointerActivation } =
		useOutletContext<AgentsPageOutletContext>();
	const location = useLocation();
	const { organizations, experiments } = useDashboard();
	const { permissions } = useAuthenticated();
	const chatProjectsEnabled = organizations.length > 0;

	const isDesktop = !useMediaQuery(belowMdViewportMediaQuery);

	return (
		<div
			className={cn(
				"order-first flex h-12 w-full shrink-0 items-center gap-2 border-b px-4 md:order-0 md:h-auto md:w-auto md:border-b-0 md:px-4 md:py-1",
				mobileBack?.alignWithChatTopBar && "py-1.5",
				mobileTitle && "relative",
				// The row spans the page width, so only its buttons take clicks.
				floating && "pointer-events-none absolute inset-x-0 top-0 z-10",
			)}
		>
			{mobileBack ? (
				<Button
					asChild
					variant="subtle"
					size="icon"
					aria-label={mobileBack.label}
					className="pointer-events-auto size-7 shrink-0 md:hidden"
				>
					<Link to={mobileBack.to}>
						<ArrowLeftIcon />
					</Link>
				</Button>
			) : (
				<div className="pointer-events-auto inline-flex shrink-0 items-center gap-2 md:hidden">
					<NavLink to="/workspaces" className="inline-flex">
						<ProductLogo className="size-6" />
					</NavLink>
					{!isDesktop && (
						<AgentMobileSectionSwitcher
							canCreateChat={permissions.createChat}
							chatProjectsEnabled={chatProjectsEnabled}
							agentsAutomationsEnabled={experiments.includes(
								"chat-automations",
							)}
							location={location}
						/>
					)}
				</div>
			)}
			{mobileTitle && (
				<h1 className="pointer-events-none absolute inset-y-0 left-1/2 z-10 m-0 flex -translate-x-1/2 items-center whitespace-nowrap text-sm font-medium text-content-primary md:hidden">
					{mobileTitle}
				</h1>
			)}
			{isSidebarCollapsed && (
				<LeftSidebarToggle
					isOpen={false}
					onToggle={onExpandSidebar}
					className="pointer-events-auto hidden md:inline-flex"
				/>
			)}
			<div className="min-w-0 flex-1" />
			{children && isDesktop && (
				<div className="pointer-events-auto hidden items-center gap-2 md:flex">
					{children}
				</div>
			)}
			{!isDesktop && !mobileTitle && !hideMobileActions && (
				<div className="pointer-events-auto ml-auto flex items-center gap-1 md:hidden">
					<StartNewChatButton
						show={location.pathname !== "/agents"}
						search={location.search}
						onPointerActivation={onNewChatPointerActivation}
					/>
					<NotificationsInbox
						triggerVariant="mobile"
						fetchNotifications={API.getInboxNotifications}
						markAllAsRead={API.markAllInboxNotificationsAsRead}
						markNotificationAsRead={(notificationId) =>
							API.updateInboxNotificationReadStatus(notificationId, {
								is_read: true,
							})
						}
					/>
					<AgentMobileUserMenu />
				</div>
			)}
		</div>
	);
};

type AgentMobileSectionSwitcherProps = {
	canCreateChat: boolean;
	chatProjectsEnabled: boolean;
	agentsAutomationsEnabled: boolean;
	location: ReturnType<typeof useLocation>;
};

const AgentMobileSectionSwitcher: React.FC<AgentMobileSectionSwitcherProps> = ({
	canCreateChat,
	chatProjectsEnabled,
	agentsAutomationsEnabled,
	location,
}) => {
	const adminPermissions = useAdminSettingsPermissions();
	const proxyContextValue = useProxy();

	return (
		<SectionSwitcher
			adminPermissions={adminPermissions}
			canCreateChat={canCreateChat}
			proxyContextValue={proxyContextValue}
			agentsProjectsEnabled={chatProjectsEnabled}
			agentsProjectsSearch={normalizeLocationSearch(location.search)}
			agentsSettingsState={{ from: location.pathname + location.search }}
			agentsAutomationsEnabled={agentsAutomationsEnabled}
			agentsAutomationsSearch={normalizeLocationSearch(location.search)}
			triggerAriaLabel="Agents navigation"
		/>
	);
};

const AgentMobileUserMenu: React.FC = () => {
	const { appearance, buildInfo } = useDashboard();
	const { user, permissions, signOut } = useAuthenticated();

	return (
		<div className="pointer-events-auto flex size-7 items-center justify-center md:hidden">
			<UserDropdown
				user={user}
				buildInfo={buildInfo}
				supportLinks={
					appearance.support_links?.filter((link) => !isNavbarLink(link)) ?? []
				}
				codernautsEnabled={appearance.codernauts_enabled}
				onSignOut={signOut}
				canViewLicenses={permissions.viewAllLicenses}
				avatarSize="sm"
			/>
		</div>
	);
};
