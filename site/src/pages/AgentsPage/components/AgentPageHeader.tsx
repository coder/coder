import { cn } from "cn";
import {
	ArrowLeftIcon,
	BellIcon,
	BellOffIcon,
	EllipsisIcon,
	FoldersIcon,
	RotateCwFadingClockIcon,
	SettingsIcon,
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
import { getErrorMessage } from "#/api/errors";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { ProductLogo } from "#/components/Icons/ProductLogo";
import { Spinner } from "#/components/Spinner/Spinner";
import { toast } from "#/components/Toaster/toast";
import { useWebpushNotifications } from "#/contexts/useWebpushNotifications";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { isNavbarLink } from "#/modules/dashboard/Navbar/NavbarView";
import { UserDropdown } from "#/modules/dashboard/Navbar/UserDropdown/UserDropdown";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { getChimeEnabled, setChimeEnabled } from "../utils/chime";
import { LeftSidebarToggle } from "./ChatsSidebar/LeftSidebarToggle";
import { normalizeLocationSearch } from "./ChatsSidebar/locationSearch";

type AgentPageHeaderProps = {
	children?: React.ReactNode;
	/** When set, shows a back link on mobile instead of the logo
	 *  and hides the mobile actions menu. `alignWithChatTopBar` gives the
	 *  row the chat top bar's mobile padding, so both back links sit in the
	 *  same place. */
	mobileBack?: { to: To; label: string; alignWithChatTopBar?: boolean };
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
	floating = false,
	chimeEnabled: controlledChimeEnabled,
	onToggleChime,
	webPush: controlledWebPush,
	onToggleNotifications,
}) => {
	const { isSidebarCollapsed, onExpandSidebar } =
		useOutletContext<AgentsPageOutletContext>();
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
				"order-first flex shrink-0 items-center gap-2 sm:order-0 sm:px-4 sm:py-1",
				mobileBack?.alignWithChatTopBar
					? "px-4 py-1.5"
					: "pl-4 pr-2 pt-3 pb-0.5",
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
				</div>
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
			{/* Mobile: meatball menu with all actions */}
			{!mobileBack && !isDesktop && (
				<>
					<DropdownMenu>
						<DropdownMenuTrigger asChild>
							<Button
								variant="subtle"
								size="icon"
								aria-label="More options"
								className="pointer-events-auto size-7 text-content-secondary hover:text-content-primary sm:hidden"
							>
								<EllipsisIcon />
							</Button>
						</DropdownMenuTrigger>
						<DropdownMenuContent
							align="end"
							className="mobile-full-width-dropdown mobile-full-width-dropdown-top **:[[role=menuitem]]:text-sm"
						>
							<AgentMobileNavigation />
							<DropdownMenuItem
								onSelect={(e) => {
									e.preventDefault();
									handleChimeToggle();
								}}
							>
								{chimeEnabled ? (
									<Volume2Icon className="size-icon-sm" />
								) : (
									<VolumeOffIcon className="size-icon-sm" />
								)}
								{chimeEnabled ? "Turn sound off" : "Turn sound on"}
							</DropdownMenuItem>
							{webPush.enabled && (
								<DropdownMenuItem
									onSelect={(e) => {
										e.preventDefault();
										void handleNotificationToggle();
									}}
									disabled={webPush.loading}
								>
									{webPush.loading ? (
										<Spinner size="sm" loading className="h-icon w-icon-sm" />
									) : webPush.subscribed ? (
										<BellIcon className="size-icon-sm" />
									) : (
										<BellOffIcon className="size-icon-sm" />
									)}
									{webPush.subscribed
										? "Turn notifications off"
										: "Turn notifications on"}
								</DropdownMenuItem>
							)}
						</DropdownMenuContent>
					</DropdownMenu>
					<AgentMobileUserMenu />
				</>
			)}
		</div>
	);
};

// The sidebar's account footer hides on a small screen.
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

const AgentMobileNavigation: React.FC = () => {
	const location = useLocation();
	// Projects need an organization, as in the sidebar.
	const { organizations, experiments } = useDashboard();
	const chatProjectsEnabled = organizations.length > 0;

	return (
		<>
			{/* The sidebar's Projects item hides on a small screen. */}
			{chatProjectsEnabled && (
				<DropdownMenuItem asChild>
					<Link
						to={{
							pathname: "/agents/projects",
							search: normalizeLocationSearch(location.search),
						}}
					>
						<FoldersIcon className="size-icon-sm" />
						Projects
					</Link>
				</DropdownMenuItem>
			)}
			{experiments.includes("chat-automations") && (
				<DropdownMenuItem asChild>
					<Link
						to={{
							pathname: "/agents/automations",
							search: normalizeLocationSearch(location.search),
						}}
					>
						<RotateCwFadingClockIcon className="size-icon-sm" />
						Automations
					</Link>
				</DropdownMenuItem>
			)}
			<DropdownMenuItem asChild>
				<Link
					to="/agents/settings"
					state={{ from: location.pathname + location.search }}
				>
					<SettingsIcon className="size-icon-sm" />
					Settings
				</Link>
			</DropdownMenuItem>
		</>
	);
};
