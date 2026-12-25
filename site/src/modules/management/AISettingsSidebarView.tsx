import { cn } from "cn";
import {
	Link,
	NavLink,
	type To,
	useMatch,
	useSearchParams,
} from "react-router";
import type { Organization } from "#/api/typesGenerated";
import type { MobileSettingsBreadcrumbMenuItem } from "#/components/MobileSettingsBreadcrumb/MobileSettingsBreadcrumb";
import {
	Sidebar as BaseSidebar,
	SettingsSidebarNavItem as SidebarNavItem,
} from "#/components/Sidebar/Sidebar";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	canAccessAnyChatModelConfig,
	type Permissions,
} from "#/modules/permissions";
import { modelOrganizationSearchParam } from "#/pages/AISettingsPage/ModelsPage/organizationModels";

type AISettingsSidebarViewProps = {
	isLoading?: boolean;
	/** Site-wide permissions. */
	permissions: Permissions;
	canViewAISpend?: boolean;
	canAccessOrganizationModels?: boolean;
	canShareOrganizationMCPServers?: boolean;
	canViewOrganizationInstructions: boolean;
	/** Organizations whose skills the user can read. */
	skillOrganizations?: readonly Organization[];
};

const SubNavItem: React.FC<{ href: To; children?: React.ReactNode }> = ({
	href,
	children,
}) => (
	<NavLink
		to={href}
		className={({ isActive }) =>
			cn(
				"relative -ml-px text-sm text-content-secondary no-underline font-medium py-2 pl-4 pr-3 transition-colors",
				"border-l border-l-transparent hover:text-content-primary",
				isActive &&
					"border-l-content-primary font-semibold text-content-primary",
			)
		}
	>
		{children}
	</NavLink>
);

const SubNavGroup: React.FC<{ children: React.ReactNode }> = ({ children }) => (
	<div className="flex flex-col gap-1 ml-3 border-l border-l-border">
		{children}
	</div>
);

const organizationScopedPath = (
	pathname: string,
	organizationName: string | null,
): To => ({
	pathname,
	search: organizationName
		? new URLSearchParams({
				[modelOrganizationSearchParam]: organizationName,
			}).toString()
		: "",
});

type AISettingsSidebarNavigationItem = Readonly<{
	label: string;
	to: To;
	models?: boolean;
}>;

type AISettingsSidebarNavigation = Readonly<{
	primary: AISettingsSidebarNavigationItem[];
	groups: AISettingsSidebarNavigationItem[][];
}>;

const getAISettingsNavigation = (
	{
		permissions,
		canViewAISpend = false,
		canAccessOrganizationModels = false,
		canShareOrganizationMCPServers = false,
		canViewOrganizationInstructions,
		skillOrganizations = [],
	}: AISettingsSidebarViewProps,
	organizationName: string | null,
): AISettingsSidebarNavigation => {
	const modelsPath = organizationScopedPath(
		"/ai/settings/models",
		organizationName,
	);
	const spendPath = organizationScopedPath(
		"/ai/settings/spend",
		organizationName,
	);
	const coderAgentsPath = organizationScopedPath(
		"/ai/settings/coder-agents",
		organizationName,
	);
	const mcpServersPath = organizationScopedPath(
		"/ai/settings/mcp-servers",
		organizationName,
	);
	const addMCPServerPath = organizationScopedPath(
		"/ai/settings/mcp-servers/add",
		organizationName,
	);
	const instructionsPath = organizationScopedPath(
		"/ai/settings/instructions",
		organizationName,
	);
	// Skills only keeps the organization when the user can read its page.
	const skillsPath = organizationScopedPath(
		"/ai/settings/skills",
		skillOrganizations.some(
			(organization) => organization.name === organizationName,
		)
			? organizationName
			: null,
	);
	const primary = [
		...(permissions.viewDeploymentConfig
			? [{ label: "AI Governance", to: "/ai/settings/governance" }]
			: []),
		...(canViewAISpend ? [{ label: "Spend", to: spendPath }] : []),
		...(permissions.viewAIGatewayKeys
			? [{ label: "AI Gateway keys", to: "/ai/settings/gateway-keys" }]
			: []),
		...(permissions.viewAnyAIProviderConfig
			? [{ label: "Providers", to: "/ai/settings/providers" }]
			: []),
		...(canAccessAnyChatModelConfig(permissions) || canAccessOrganizationModels
			? [{ label: "Models", to: modelsPath, models: true }]
			: []),
		...(permissions.editDeploymentConfig || canAccessOrganizationModels
			? [{ label: "Coder Agents", to: coderAgentsPath }]
			: []),
	];
	const groups: AISettingsSidebarNavigationItem[][] = [];

	if (permissions.editDeploymentConfig) {
		groups.push([
			{ label: "MCP servers", to: mcpServersPath },
			...(permissions.updateAnyTemplate
				? [{ label: "Templates", to: "/ai/settings/templates" }]
				: []),
			{ label: "Instructions", to: instructionsPath },
			...(permissions.viewAnyOrganizationSkills
				? [{ label: "Skills", to: skillsPath }]
				: []),
			{ label: "Lifecycle", to: "/ai/settings/lifecycle" },
		]);
	}

	if (
		!permissions.editDeploymentConfig &&
		(permissions.viewAnyMCPServerConfigs ||
			permissions.createAnyMCPServerConfig ||
			permissions.updateAnyMCPServerConfig ||
			permissions.deleteAnyMCPServerConfig ||
			canShareOrganizationMCPServers)
	) {
		groups.push([
			{
				label: "MCP servers",
				to:
					permissions.viewAnyMCPServerConfigs ||
					permissions.updateAnyMCPServerConfig ||
					permissions.deleteAnyMCPServerConfig ||
					canShareOrganizationMCPServers
						? mcpServersPath
						: addMCPServerPath,
			},
		]);
	}
	if (!permissions.editDeploymentConfig && permissions.updateAnyTemplate) {
		groups.push([{ label: "Templates", to: "/ai/settings/templates" }]);
	}
	if (
		!permissions.editDeploymentConfig &&
		(permissions.viewDeploymentConfig || canViewOrganizationInstructions)
	) {
		groups.push([{ label: "Instructions", to: instructionsPath }]);
	}
	if (
		!permissions.editDeploymentConfig &&
		permissions.viewAnyOrganizationSkills
	) {
		groups.push([{ label: "Skills", to: skillsPath }]);
	}

	return { primary, groups };
};

/** Returns the AI settings links currently available in the sidebar. */
export const getAISettingsNavigationItems = (
	props: AISettingsSidebarViewProps,
	organizationName: string | null,
): MobileSettingsBreadcrumbMenuItem[] => {
	const navigation = getAISettingsNavigation(props, organizationName);
	return [...navigation.primary, ...navigation.groups.flat()];
};

const ModelsSidebarNavItem: React.FC<{ href: To }> = ({ href }) => {
	const legacyMatch = useMatch("/ai/settings/models/*");
	const organizationMatch = useMatch(
		"/ai/settings/organizations/:organization/models/*",
	);
	const isActive = legacyMatch !== null || organizationMatch !== null;

	return (
		<Link
			to={href}
			aria-current={isActive ? "page" : undefined}
			className={cn(
				"relative text-sm text-content-secondary no-underline font-medium py-2 px-3 hover:bg-surface-secondary rounded-md transition ease-in-out duration-150",
				isActive && "font-semibold text-content-primary",
			)}
		>
			Models
		</Link>
	);
};

const SidebarSkeleton: React.FC = () => (
	<BaseSidebar>
		<div className="flex flex-col gap-1">
			{Array.from({ length: 5 }, (_, index) => (
				<div key={index} className="py-2 px-3">
					<Skeleton variant="text" width={120} className="my-1.5" />
				</div>
			))}
		</div>
	</BaseSidebar>
);

const AISettingsSidebarView: React.FC<AISettingsSidebarViewProps> = ({
	isLoading = false,
	permissions,
	canViewAISpend = false,
	canAccessOrganizationModels = false,
	canShareOrganizationMCPServers = false,
	canViewOrganizationInstructions,
	skillOrganizations = [],
}) => {
	const [searchParams] = useSearchParams();
	const organizationName = searchParams.get(modelOrganizationSearchParam);
	const navigation = getAISettingsNavigation(
		{
			permissions,
			canViewAISpend,
			canAccessOrganizationModels,
			canShareOrganizationMCPServers,
			canViewOrganizationInstructions,
			skillOrganizations,
		},
		organizationName,
	);

	if (isLoading) {
		return <SidebarSkeleton />;
	}

	return (
		<BaseSidebar>
			<div className="flex flex-col gap-1">
				{navigation.primary.map((item) =>
					item.models ? (
						<ModelsSidebarNavItem href={item.to} key={item.label} />
					) : (
						<SidebarNavItem href={item.to} key={item.label}>
							{item.label}
						</SidebarNavItem>
					),
				)}
				{navigation.groups.map((group) => (
					<SubNavGroup key={group[0].label}>
						{group.map((item) => (
							<SubNavItem href={item.to} key={item.label}>
								{item.label}
							</SubNavItem>
						))}
					</SubNavGroup>
				))}
			</div>
		</BaseSidebar>
	);
};

export default AISettingsSidebarView;
