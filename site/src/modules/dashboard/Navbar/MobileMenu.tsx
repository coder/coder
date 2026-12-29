import { cn } from "cn";
import {
	ChevronRightIcon,
	CircleHelpIcon,
	MenuIcon,
	RadioIcon,
	XIcon,
} from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import type * as TypesGen from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { Button } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { ExternalImage } from "#/components/ExternalImage/ExternalImage";
import { Latency } from "#/components/Latency/Latency";
import { toast } from "#/components/Toaster/toast";
import type { ProxyContextValue } from "#/contexts/ProxyContext";
import { getLatencyColor } from "#/utils/latency";
import {
	AdminSettingsItems,
	type AdminSettingsPermissions,
	canViewAdminSettings,
} from "./AdminSettings";
import { sortProxiesByLatency } from "./proxyUtils";

const itemStyles = {
	default: "px-9 h-10 no-underline",
	sub: "pl-12",
	open: "text-content-primary",
};

type MobileMenuProps = {
	proxyContextValue?: ProxyContextValue;
	adminPermissions: AdminSettingsPermissions;
	user?: TypesGen.User;
	supportLinks?: readonly TypesGen.LinkConfig[];
	onSignOut: () => void;
};

/** Renders dashboard navigation and account sections in the mobile menu. */
export const MobileMenu: React.FC<MobileMenuProps> = ({
	adminPermissions,
	proxyContextValue,
	user,
	supportLinks,
	onSignOut,
}) => {
	const [open, setOpen] = useState(false);

	return (
		<DropdownMenu open={open} onOpenChange={setOpen}>
			{open && <div className="fixed inset-0 top-18 z-10 bg-surface-primary" />}
			<DropdownMenuTrigger asChild>
				<Button
					aria-label={open ? "Close menu" : "Open menu"}
					size="icon-lg"
					variant="subtle"
				>
					{open ? <XIcon /> : <MenuIcon />}
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent
				className="w-screen max-w-none border-0 border-b p-0 py-2"
				sideOffset={17}
			>
				<DropdownMenuItem asChild className={itemStyles.default}>
					<Link to="/workspaces">Workspaces</Link>
				</DropdownMenuItem>
				<DropdownMenuItem asChild className={itemStyles.default}>
					<Link to="/templates">Templates</Link>
				</DropdownMenuItem>
				<DropdownMenuItem asChild className={itemStyles.default}>
					<Link to="/agents">Agents</Link>
				</DropdownMenuItem>
				<DropdownMenuSeparator />
				<ProxySettingsSub proxyContextValue={proxyContextValue} />

				{canViewAdminSettings(adminPermissions) && (
					<>
						<DropdownMenuSeparator />
						<AdminSettingsSub permissions={adminPermissions} />
					</>
				)}
				<DropdownMenuSeparator />
				<UserSettingsSub
					user={user}
					supportLinks={supportLinks}
					onSignOut={onSignOut}
				/>
			</DropdownMenuContent>
		</DropdownMenu>
	);
};

type ProxySettingsSubProps = {
	proxyContextValue?: ProxyContextValue;
};

const ProxySettingsSub: React.FC<ProxySettingsSubProps> = ({
	proxyContextValue,
}) => {
	const selectedProxy = proxyContextValue?.proxy.proxy;
	const [open, setOpen] = useState(false);

	if (!proxyContextValue || !selectedProxy) {
		return null;
	}

	const latency = proxyContextValue.proxyLatencies[selectedProxy.id];

	return (
		<Collapsible open={open} onOpenChange={setOpen}>
			<ProxySettingsTrigger
				selectedProxy={selectedProxy}
				latency={latency}
				open={open}
				onToggle={() => setOpen((prev) => !prev)}
			/>
			<CollapsibleContent>
				<ProxySettingsOptions
					proxyContextValue={proxyContextValue}
					onProxySelected={() => setOpen(false)}
				/>
			</CollapsibleContent>
		</Collapsible>
	);
};

type ProxySettingsTriggerProps = {
	selectedProxy: NonNullable<ProxyContextValue["proxy"]["proxy"]>;
	latency: ProxyContextValue["proxyLatencies"][string] | undefined;
	open: boolean;
	onToggle: () => void;
};

const ProxySettingsTrigger: React.FC<ProxySettingsTriggerProps> = ({
	selectedProxy,
	latency,
	open,
	onToggle,
}) => (
	<CollapsibleTrigger asChild>
		<DropdownMenuItem
			className={cn(itemStyles.default, open && itemStyles.open)}
			onClick={(event) => {
				event.preventDefault();
				onToggle();
			}}
		>
			Workspace proxy settings:
			<span className="leading-none flex items-center gap-1">
				<span className="sr-only">
					Latency for {selectedProxy.display_name || selectedProxy.name}
				</span>
				<RadioIcon
					aria-hidden="true"
					className={cn("size-4", getLatencyColor(latency?.latencyMS, "icon"))}
				/>
				<Latency
					className={latency?.latencyMS ? "text-content-primary" : undefined}
					latency={latency?.latencyMS}
				/>
			</span>
			<ChevronRightIcon className={cn("ml-auto", open && "rotate-90")} />
		</DropdownMenuItem>
	</CollapsibleTrigger>
);

type ProxySettingsOptionsProps = {
	proxyContextValue: ProxyContextValue;
	onProxySelected: () => void;
};

const ProxySettingsOptions: React.FC<ProxySettingsOptionsProps> = ({
	proxyContextValue,
	onProxySelected,
}) => (
	<>
		{sortProxiesByLatency(
			proxyContextValue.proxies ?? [],
			proxyContextValue.proxyLatencies,
		).map((proxy) => {
			const latency = proxyContextValue.proxyLatencies[proxy.id];
			return (
				<DropdownMenuItem
					className={cn(itemStyles.default, itemStyles.sub)}
					key={proxy.id}
					onClick={(event) => {
						event.preventDefault();
						if (!proxy.healthy) {
							toast.error("Failed to select proxy.", {
								description: "Please select a healthy workspace proxy.",
							});
							return;
						}

						proxyContextValue.setProxy(proxy);
						onProxySelected();
					}}
				>
					<ExternalImage
						className="size-4"
						src={proxy.icon_url}
						alt={proxy.name}
					/>
					{proxy.display_name || proxy.name}
					{latency ? (
						<Latency className="ml-auto" latency={latency.latencyMS} />
					) : (
						<CircleHelpIcon className="ml-auto" />
					)}
				</DropdownMenuItem>
			);
		})}
		<DropdownMenuSeparator />
		<DropdownMenuItem
			asChild
			className={cn(itemStyles.default, itemStyles.sub)}
		>
			<Link to="/deployment/workspace-proxies">Proxy settings</Link>
		</DropdownMenuItem>
		<DropdownMenuItem
			className={cn(itemStyles.default, itemStyles.sub)}
			onClick={(event) => {
				event.stopPropagation();
				proxyContextValue.refetchProxyLatencies();
			}}
		>
			Refresh latencies
		</DropdownMenuItem>
	</>
);

type CollapsibleMenuSectionProps = {
	trigger: React.ReactNode;
	children: React.ReactNode;
};

const CollapsibleMenuSection: React.FC<CollapsibleMenuSectionProps> = ({
	trigger,
	children,
}) => {
	const [open, setOpen] = useState(false);

	return (
		<Collapsible open={open} onOpenChange={setOpen}>
			<CollapsibleTrigger asChild>
				<DropdownMenuItem
					className={cn(itemStyles.default, open && itemStyles.open)}
					onClick={(event) => {
						event.preventDefault();
						setOpen((prev) => !prev);
					}}
				>
					{trigger}
					<ChevronRightIcon className={cn("ml-auto", open && "rotate-90")} />
				</DropdownMenuItem>
			</CollapsibleTrigger>
			<CollapsibleContent>{children}</CollapsibleContent>
		</Collapsible>
	);
};

type AdminSettingsSubProps = {
	permissions: AdminSettingsPermissions;
};

const AdminSettingsSub: React.FC<AdminSettingsSubProps> = ({ permissions }) => (
	<CollapsibleMenuSection trigger="Admin settings">
		<AdminSettingsItems
			itemClassName={cn(itemStyles.default, itemStyles.sub)}
			permissions={permissions}
		/>
	</CollapsibleMenuSection>
);

type UserSettingsSubProps = {
	user?: TypesGen.User;
	supportLinks?: readonly TypesGen.LinkConfig[];
	onSignOut: () => void;
};

const UserSettingsSub: React.FC<UserSettingsSubProps> = ({
	user,
	supportLinks,
	onSignOut,
}) => (
	<CollapsibleMenuSection
		trigger={
			<>
				<Avatar
					src={user?.avatar_url}
					fallback={user?.name || user?.username}
				/>
				User settings
			</>
		}
	>
		<DropdownMenuItem
			asChild
			className={cn(itemStyles.default, itemStyles.sub)}
		>
			<Link to="/settings/account">Account</Link>
		</DropdownMenuItem>
		<DropdownMenuItem
			className={cn(itemStyles.default, itemStyles.sub)}
			onClick={onSignOut}
		>
			Sign out
		</DropdownMenuItem>
		{supportLinks && (
			<>
				<DropdownMenuSeparator />
				{supportLinks.map((link) => (
					<DropdownMenuItem
						key={link.name}
						asChild
						className={cn(itemStyles.default, itemStyles.sub)}
					>
						<a
							href={includeOrigin(link.target)}
							target="_blank"
							rel="noreferrer"
						>
							{link.name}
						</a>
					</DropdownMenuItem>
				))}
			</>
		)}
	</CollapsibleMenuSection>
);

/** Expands app-relative support links to this deployment's origin. */
export const includeOrigin = (target: string): string => {
	if (target.startsWith("/")) {
		const baseUrl = location.origin;
		return `${baseUrl}${target}`;
	}
	return target;
};
