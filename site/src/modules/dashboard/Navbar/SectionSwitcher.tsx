import { cn } from "cn";
import {
	ChevronRightIcon,
	RadioIcon,
	RotateCwFadingClockIcon,
} from "lucide-react";
import { useState } from "react";
import { Link, useLocation } from "react-router";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import { menuMaxHeightClassName } from "#/components/DropdownMenu/menuClasses";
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

type Section = "Workspaces" | "Templates" | "Agents" | "Admin";

type SectionSwitcherProps = {
	adminPermissions: AdminSettingsPermissions;
	canCreateChat: boolean;
	proxyContextValue?: ProxyContextValue;
	agentsProjectsEnabled?: boolean;
	agentsProjectsSearch?: string;
	agentsSettingsState?: { from: string };
	agentsAutomationsEnabled?: boolean;
	agentsAutomationsSearch?: string;
	triggerAriaLabel?: string;
};

const groupButtonClassName =
	"flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-sm font-medium text-content-secondary";
const subLinkClassName =
	"-ml-px flex w-full items-center gap-2 rounded-none border-l py-2 pl-4 pr-3 text-sm font-medium text-content-secondary no-underline hover:text-content-primary";

/**
 * Provides route-aware section navigation and proxy controls for the mobile dashboard.
 */
export const SectionSwitcher: React.FC<SectionSwitcherProps> = ({
	adminPermissions,
	canCreateChat,
	proxyContextValue,
	agentsProjectsEnabled = true,
	agentsProjectsSearch,
	agentsSettingsState,
	agentsAutomationsEnabled = false,
	agentsAutomationsSearch,
	triggerAriaLabel,
}) => {
	const location = useLocation();
	const section = getSection(location.pathname);
	const [open, setOpen] = useState(false);
	const [agentsExpanded, setAgentsExpanded] = useState(section === "Agents");
	const [adminExpanded, setAdminExpanded] = useState(section === "Admin");
	const [proxyExpanded, setProxyExpanded] = useState(false);

	const handleOpenChange = (nextOpen: boolean) => {
		if (nextOpen) {
			setAgentsExpanded(section === "Agents");
			setAdminExpanded(section === "Admin");
			setProxyExpanded(false);
		}
		setOpen(nextOpen);
	};

	return (
		<DropdownMenu open={open} onOpenChange={handleOpenChange}>
			<DropdownMenuTrigger asChild>
				<Button
					variant="subtle"
					size="sm"
					className="min-w-0 gap-1 px-1.5 text-sm font-medium text-content-primary"
					aria-label={triggerAriaLabel}
				>
					{section}
					<ChevronDownIcon
						open={open}
						className="size-3.5 text-content-secondary"
					/>
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent
				tabIndex={0}
				align="start"
				alignOffset={-36}
				sideOffset={4}
				className={cn(
					"w-[min(18.3125rem,calc(100vw-1.5rem))]",
					"focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-content-link",
					menuMaxHeightClassName,
				)}
			>
				<NavigationLink to="/workspaces" active={section === "Workspaces"}>
					Workspaces
				</NavigationLink>
				<NavigationLink to="/templates" active={section === "Templates"}>
					Templates
				</NavigationLink>

				{canCreateChat && (
					<>
						<GroupButton
							label="Agents"
							open={agentsExpanded}
							active={section === "Agents"}
							onSelect={() => setAgentsExpanded((expanded) => !expanded)}
						/>
						{agentsExpanded && (
							<div
								role="group"
								aria-label="Agents pages"
								className="ml-2 flex shrink-0 flex-col gap-1 border-l border-border"
							>
								<NavigationLink
									to="/agents"
									active={isChatsPage(location.pathname)}
									sub
								>
									Chats
								</NavigationLink>
								{agentsProjectsEnabled && (
									<NavigationLink
										to="/agents/projects"
										active={isPath(location.pathname, "/agents/projects")}
										search={agentsProjectsSearch}
										sub
									>
										Projects
									</NavigationLink>
								)}
								{agentsAutomationsEnabled && (
									<NavigationLink
										to="/agents/automations"
										active={isPath(location.pathname, "/agents/automations")}
										search={agentsAutomationsSearch}
										sub
									>
										<RotateCwFadingClockIcon className="size-icon-sm" />
										Automations
									</NavigationLink>
								)}
								<NavigationLink
									to="/agents/settings"
									active={isPath(location.pathname, "/agents/settings")}
									state={agentsSettingsState}
									sub
								>
									Settings
								</NavigationLink>
							</div>
						)}
					</>
				)}

				{canViewAdminSettings(adminPermissions) && (
					<>
						<DropdownMenuSeparator className="my-2" />
						<GroupButton
							label="Admin settings"
							open={adminExpanded}
							active={section === "Admin"}
							onSelect={() => setAdminExpanded((expanded) => !expanded)}
						/>
						{adminExpanded && (
							<div
								role="group"
								aria-label="Admin settings pages"
								className="ml-2 flex shrink-0 flex-col gap-1 border-l border-border"
							>
								<AdminSettingsItems
									itemClassName={subLinkClassName}
									activePathname={location.pathname}
									permissions={adminPermissions}
								/>
							</div>
						)}
					</>
				)}

				{proxyContextValue && (
					<WorkspaceProxySection
						proxyContextValue={proxyContextValue}
						expanded={proxyExpanded}
						onExpandedChange={setProxyExpanded}
					/>
				)}
			</DropdownMenuContent>
		</DropdownMenu>
	);
};

type WorkspaceProxySectionProps = {
	proxyContextValue: ProxyContextValue;
	expanded: boolean;
	onExpandedChange: (expanded: boolean) => void;
};

const WorkspaceProxySection: React.FC<WorkspaceProxySectionProps> = ({
	proxyContextValue,
	expanded,
	onExpandedChange,
}) => {
	const selectedProxy = proxyContextValue.proxy.proxy;
	if (!selectedProxy) {
		return null;
	}

	const selectedLatencyMS =
		proxyContextValue.proxyLatencies[selectedProxy.id]?.latencyMS;

	return (
		<>
			<DropdownMenuSeparator className="my-2" />
			<DropdownMenuItem
				asChild
				className={cn(groupButtonClassName, expanded && "text-content-primary")}
				aria-expanded={expanded}
				onSelect={(event) => {
					event.preventDefault();
					onExpandedChange(!expanded);
				}}
			>
				<button type="button" className="flex w-full items-center gap-2">
					<span className="flex-1 text-left" aria-hidden="true">
						Workspace proxy
					</span>
					<span className="sr-only">
						Workspace proxy. Latency for{" "}
						{selectedProxy.display_name || selectedProxy.name}:{" "}
						{selectedLatencyMS
							? `${selectedLatencyMS.toFixed(0)} milliseconds`
							: "latency not available"}
					</span>
					<RadioIcon
						aria-hidden="true"
						className={cn("size-4", getLatencyColor(selectedLatencyMS, "icon"))}
					/>
					<ChevronRightIcon
						aria-hidden="true"
						className={cn(
							"ml-auto transition-transform",
							expanded && "rotate-90",
						)}
					/>
				</button>
			</DropdownMenuItem>
			{expanded && (
				<div
					role="group"
					aria-label="Workspace proxy regions and settings"
					className="flex shrink-0 flex-col"
				>
					{proxyContextValue.proxies &&
						sortProxiesByLatency(
							proxyContextValue.proxies,
							proxyContextValue.proxyLatencies,
						).map((proxy) => {
							const latency = proxyContextValue.proxyLatencies[proxy.id];
							return (
								<DropdownMenuItem
									key={proxy.id}
									className="py-1.5 pl-8 pr-2"
									onSelect={(event) => {
										event.preventDefault();
										if (!proxy.healthy) {
											toast.error("Failed to select proxy.", {
												description: "Please select a healthy workspace proxy.",
											});
											return;
										}

										proxyContextValue.setProxy(proxy);
										onExpandedChange(false);
									}}
								>
									<ExternalImage
										src={proxy.icon_url}
										alt=""
										className="size-4"
									/>
									<span className="min-w-0 flex-1 truncate">
										{proxy.display_name || proxy.name}
									</span>
									<Latency className="ml-auto" latency={latency?.latencyMS} />
								</DropdownMenuItem>
							);
						})}
					<DropdownMenuSeparator />
					<DropdownMenuItem asChild className="py-1.5 pl-8 pr-2">
						<Link to="/deployment/workspace-proxies">Proxy settings</Link>
					</DropdownMenuItem>
					<DropdownMenuItem
						className="py-1.5 pl-8 pr-2"
						onSelect={(event) => {
							event.preventDefault();
							proxyContextValue.refetchProxyLatencies();
						}}
					>
						Refresh latencies
					</DropdownMenuItem>
				</div>
			)}
		</>
	);
};

type NavigationLinkProps = {
	to: string;
	active: boolean;
	search?: string;
	state?: { from: string };
	sub?: boolean;
	children: React.ReactNode;
};

const NavigationLink: React.FC<NavigationLinkProps> = ({
	to,
	active,
	search,
	state,
	sub = false,
	children,
}) => (
	<DropdownMenuItem
		asChild
		className={cn(
			"w-full",
			sub && subLinkClassName,
			// The current section reads as white text; only sub-pages get the
			// left bar, as in the design.
			active && "text-content-primary",
			active && sub && "border-content-primary font-semibold",
		)}
	>
		<Link
			to={search ? { pathname: to, search } : to}
			state={state}
			aria-current={active ? "page" : undefined}
		>
			{children}
		</Link>
	</DropdownMenuItem>
);

type GroupButtonProps = {
	label: string;
	open: boolean;
	active: boolean;
	onSelect: () => void;
};

const GroupButton: React.FC<GroupButtonProps> = ({
	label,
	open,
	active,
	onSelect,
}) => (
	<DropdownMenuItem
		asChild
		className={cn(groupButtonClassName, active && "text-content-primary")}
		onSelect={(event) => {
			event.preventDefault();
			onSelect();
		}}
	>
		<button
			type="button"
			aria-expanded={open}
			className="flex w-full items-center gap-2"
		>
			<span className="flex-1 text-left">{label}</span>
			<ChevronRightIcon
				aria-hidden="true"
				className={cn("ml-auto transition-transform", open && "rotate-90")}
			/>
		</button>
	</DropdownMenuItem>
);

function getSection(pathname: string): Section {
	if (isPath(pathname, "/templates")) {
		return "Templates";
	}
	if (isPath(pathname, "/agents")) {
		return "Agents";
	}
	if (
		[
			"/deployment",
			"/organizations",
			"/ai",
			"/audit",
			"/connectionlog",
			"/ai-gateway",
			"/health",
		].some((path) => isPath(pathname, path))
	) {
		return "Admin";
	}
	return "Workspaces";
}

function isChatsPage(pathname: string): boolean {
	return (
		isPath(pathname, "/agents") &&
		!isPath(pathname, "/agents/projects") &&
		!isPath(pathname, "/agents/settings")
	);
}

function isPath(pathname: string, path: string): boolean {
	return pathname === path || pathname.startsWith(`${path}/`);
}
