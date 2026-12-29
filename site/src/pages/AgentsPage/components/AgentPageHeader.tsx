import { cn } from "cn";
import {
	ArrowLeftIcon,
	BellIcon,
	BellOffIcon,
	SquarePenIcon,
	Volume2Icon,
	VolumeOffIcon,
} from "lucide-react";
import { useState } from "react";
import {
	Link,
	NavLink,
	type To,
	useLocation,
	useOutletContext,
} from "react-router";
import { API } from "#/api/api";
import { getErrorMessage } from "#/api/errors";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenuCheckboxItem,
	DropdownMenuSeparator,
} from "#/components/DropdownMenu/DropdownMenu";
import { ProductLogo } from "#/components/Icons/ProductLogo";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import { useProxy } from "#/contexts/ProxyContext";
import { useWebpushNotifications } from "#/contexts/useWebpushNotifications";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { SectionSwitcher } from "#/modules/dashboard/Navbar/SectionSwitcher";
import { isNavbarLink } from "#/modules/dashboard/Navbar/NavbarView";
import { UserDropdown } from "#/modules/dashboard/Navbar/UserDropdown/UserDropdown";
import { useAdminSettingsPermissions } from "#/modules/dashboard/Navbar/useAdminSettingsPermissions";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { NotificationsInbox } from "#/modules/notifications/NotificationsInbox/NotificationsInbox";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { getChimeEnabled, setChimeEnabled } from "../utils/chime";
import { buildNewChatSearch } from "../utils/navigation";
import { LeftSidebarToggle } from "./ChatsSidebar/LeftSidebarToggle";
import { normalizeLocationSearch } from "./ChatsSidebar/locationSearch";

type AgentPageHeaderProps = {
	children?: React.ReactNode;
	/** Shows a mobile back link instead of the logo and section switcher. */
	mobileBack?: { to: To; label: string; alignWithChatTopBar?: boolean };
	/** Adds a centered mobile title and hides the mobile action row. */
	mobileTitle?: string;
	/** Overlays the page instead of taking its own row. */
	floating?: boolean;
	chimeEnabled?: boolean;
	onToggleChime?: () => void;
	webPush?: ReturnType<typeof useWebpushNotifications>;
	onToggleNotifications?: () => Promise<void> | void;
};

export const AgentPageHeader: React.FC<AgentPageHeaderProps> = ({
	children,
	mobileBack,
	mobileTitle,
	floating = false,
	chimeEnabled: controlledChimeEnabled,
	onToggleChime,
	webPush: controlledWebPush,
	onToggleNotifications,
}) => {
	const { isSidebarCollapsed, onExpandSidebar } =
		useOutletContext<AgentsPageOutletContext>();
	const location = useLocation();
	const { organizations } = useDashboard();
	const { permissions } = useAuthenticated();
	const chatProjectsEnabled = organizations.length > 0;

	const [internalChimeEnabled, setInternalChimeEnabled] =
		useState(getChimeEnabled);
	const internalWebPush = useWebpushNotifications();
	const chimeEnabled = controlledChimeEnabled ?? internalChimeEnabled;
	const webPush = controlledWebPush ?? internalWebPush;
	const isDesktop = useMediaQuery("(min-width: 640px)");

	const handleChimeToggle = () => {
		if (onToggleChime) {
			onToggleChime();
			return;
		}
		const next = !chimeEnabled;
		setInternalChimeEnabled(next);
		setChimeEnabled(next);
	};

	const handleNotificationToggle = async () => {
		if (onToggleNotifications) {
			await onToggleNotifications();
			return;
		}
		try {
			if (webPush.subscribed) {
				await webPush.unsubscribe();
			} else {
				await webPush.subscribe();
			}
		} catch (error) {
			const action = webPush.subscribed ? "disable" : "enable";
			toast.error(getErrorMessage(error, `Failed to ${action} notifications.`));
		}
	};

	return (
		<div
			className={cn(
				"order-first flex h-12 w-full shrink-0 items-center gap-2 border-b px-4 sm:order-0 sm:h-auto sm:w-auto sm:border-b-0 sm:px-4 sm:py-1",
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
					className="pointer-events-auto size-7 shrink-0 sm:hidden"
				>
					<Link to={mobileBack.to}>
						<ArrowLeftIcon />
					</Link>
				</Button>
			) : (
				<div className="pointer-events-auto inline-flex shrink-0 items-center gap-2 sm:hidden">
					<NavLink to="/workspaces" className="inline-flex">
						<ProductLogo className="size-6" />
					</NavLink>
					{!isDesktop && (
						<AgentMobileSectionSwitcher
							canCreateChat={permissions.createChat}
							chatProjectsEnabled={chatProjectsEnabled}
							location={location}
							chimeEnabled={chimeEnabled}
							onToggleChime={handleChimeToggle}
							webPush={webPush}
							onToggleNotifications={handleNotificationToggle}
						/>
					)}
				</div>
			)}
			{mobileTitle && (
				<h1 className="pointer-events-none absolute inset-y-0 left-1/2 z-10 m-0 flex -translate-x-1/2 items-center whitespace-nowrap text-sm font-medium text-content-primary sm:hidden">
					{mobileTitle}
				</h1>
			)}
			{isSidebarCollapsed && (
				<LeftSidebarToggle
					isOpen={false}
					onToggle={onExpandSidebar}
					className="pointer-events-auto hidden sm:inline-flex"
				/>
			)}
			<div className="min-w-0 flex-1" />
			{children && isDesktop && (
				<div className="pointer-events-auto hidden items-center gap-2 sm:flex">
					{children}
				</div>
			)}
			{!isDesktop && !mobileTitle && (
				<div className="pointer-events-auto ml-auto flex items-center gap-1 sm:hidden">
					{location.pathname !== "/agents" && (
						<Button
							asChild
							variant="subtle"
							size="icon-md"
							aria-label="Start a new chat"
							className="text-content-secondary hover:text-content-primary"
						>
							<Link
								to={{
									pathname: "/agents",
									search: buildNewChatSearch(location.search),
								}}
							>
								<SquarePenIcon />
							</Link>
						</Button>
					)}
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
	location: ReturnType<typeof useLocation>;
	chimeEnabled: boolean;
	onToggleChime: () => void;
	webPush: ReturnType<typeof useWebpushNotifications>;
	onToggleNotifications: () => Promise<void> | void;
};

const AgentMobileSectionSwitcher: React.FC<AgentMobileSectionSwitcherProps> = ({
	canCreateChat,
	chatProjectsEnabled,
	location,
	chimeEnabled,
	onToggleChime,
	webPush,
	onToggleNotifications,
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
			agentsGroupFooter={
				<>
					<DropdownMenuSeparator className="my-2" />
					<DropdownMenuCheckboxItem
						checked={chimeEnabled}
						onCheckedChange={onToggleChime}
						onSelect={(event) => event.preventDefault()}
					>
						{chimeEnabled ? (
							<Volume2Icon className="size-icon-sm" />
						) : (
							<VolumeOffIcon className="size-icon-sm" />
						)}
						Completion chime
					</DropdownMenuCheckboxItem>
					{webPush.enabled && (
						<DropdownMenuCheckboxItem
							checked={webPush.subscribed}
							disabled={webPush.loading}
							onCheckedChange={() => {
								void onToggleNotifications();
							}}
							onSelect={(event) => event.preventDefault()}
						>
							{webPush.loading ? (
								<Spinner size="sm" loading className="h-icon w-icon-sm" />
							) : webPush.subscribed ? (
								<BellIcon className="size-icon-sm" />
							) : (
								<BellOffIcon className="size-icon-sm" />
							)}
							Push notifications
						</DropdownMenuCheckboxItem>
					)}
				</>
			}
		/>
	);
};

const AgentMobileUserMenu: React.FC = () => {
	const { appearance, buildInfo } = useDashboard();
	const { user, permissions, signOut } = useAuthenticated();

	return (
		<div className="pointer-events-auto flex size-7 items-center justify-center sm:hidden">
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
