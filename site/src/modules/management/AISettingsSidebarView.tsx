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
	/** The user has Coder Agents access in an organization. */
	canAccessCoderAgents?: boolean;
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

type AISettingsNavigationPaths = Readonly<{
	models: To;
	spend: To;
	coderAgents: To;
	mcpServers: To;
	addMCPServer: To;
	instructions: To;
	skills: To;
}>;

const getAISettingsNavigationPaths = (
	organizationName: string | null,
	skillOrganizations: readonly Organization[],
): AISettingsNavigationPaths => ({
	models: organizationScopedPath("/ai/settings/models", organizationName),
	spend: organizationScopedPath("/ai/settings/spend", organizationName),
	coderAgents: organizationScopedPath(
		"/ai/settings/coder-agents",
		organizationName,
	),
	mcpServers: organizationScopedPath(
		"/ai/settings/mcp-servers",
		organizationName,
	),
	addMCPServer: organizationScopedPath(
		"/ai/settings/mcp-servers/add",
		organizationName,
	),
	instructions: organizationScopedPath(
		"/ai/settings/instructions",
		organizationName,
	),
	// Skills only keeps the organization when the user can read its page.
	skills: organizationScopedPath(
		"/ai/settings/skills",
		skillOrganizations.some(
			(organization) => organization.name === organizationName,
		)
			? organizationName
			: null,
	),
});

const getPrimaryAISettingsNavigation = (
	{
		permissions,
		canViewAISpend = false,
		canAccessOrganizationModels = false,
		canAccessCoderAgents = false,
	}: AISettingsSidebarViewProps,
	paths: AISettingsNavigationPaths,
): AISettingsSidebarNavigationItem[] => [
	...(permissions.viewDeploymentConfig
		? [{ label: "AI Governance", to: "/ai/settings/governance" }]
		: []),
	...(canViewAISpend ? [{ label: "Spend", to: paths.spend }] : []),
	...(permissions.viewAIGatewayKeys
		? [{ label: "AI Gateway keys", to: "/ai/settings/gateway-keys" }]
		: []),
	...(permissions.viewAnyAIProviderConfig
		? [{ label: "Providers", to: "/ai/settings/providers" }]
		: []),
	...(canAccessAnyChatModelConfig(permissions) || canAccessOrganizationModels
		? [{ label: "Models", to: paths.models, models: true }]
		: []),
	// The models pages also open to users who can only read AI Governance
	// models, and the Coder Agents page doesn't.
	...(permissions.editDeploymentConfig || canAccessCoderAgents
		? [{ label: "Coder Agents", to: paths.coderAgents }]
		: []),
];

const getDeploymentAISettingsNavigationGroup = (
	permissions: AISettingsSidebarViewProps["permissions"],
	paths: AISettingsNavigationPaths,
): AISettingsSidebarNavigationItem[] => [
	{ label: "MCP servers", to: paths.mcpServers },
	...(permissions.updateAnyTemplate
		? [{ label: "Templates", to: "/ai/settings/templates" }]
		: []),
	{ label: "Instructions", to: paths.instructions },
	...(permissions.viewAnyOrganizationSkills
		? [{ label: "Skills", to: paths.skills }]
		: []),
	{ label: "Lifecycle", to: "/ai/settings/lifecycle" },
];

const getOrganizationMCPServerNavigationGroup = (
	permissions: Permissions,
	canShareOrganizationMCPServers: boolean,
	paths: AISettingsNavigationPaths,
): AISettingsSidebarNavigationItem[] => {
	const canManageMCPServers =
		permissions.viewAnyMCPServerConfigs ||
		permissions.updateAnyMCPServerConfig ||
		permissions.deleteAnyMCPServerConfig;
	if (
		!canManageMCPServers &&
		!permissions.createAnyMCPServerConfig &&
		!canShareOrganizationMCPServers
	) {
		return [];
	}

	return [
		{
			label: "MCP servers",
			to:
				canManageMCPServers || canShareOrganizationMCPServers
					? paths.mcpServers
					: paths.addMCPServer,
		},
	];
};

const getOrganizationAISettingsNavigationGroups = (
	{
		permissions,
		canShareOrganizationMCPServers = false,
		canViewOrganizationInstructions,
	}: AISettingsSidebarViewProps,
	paths: AISettingsNavigationPaths,
): AISettingsSidebarNavigationItem[][] =>
	[
		getOrganizationMCPServerNavigationGroup(
			permissions,
			canShareOrganizationMCPServers,
			paths,
		),
		...(permissions.updateAnyTemplate
			? [[{ label: "Templates", to: "/ai/settings/templates" }]]
			: []),
		...(permissions.viewDeploymentConfig || canViewOrganizationInstructions
			? [[{ label: "Instructions", to: paths.instructions }]]
			: []),
		...(permissions.viewAnyOrganizationSkills
			? [[{ label: "Skills", to: paths.skills }]]
			: []),
	].filter((group) => group.length > 0);

const getAISettingsNavigationGroups = (
	props: AISettingsSidebarViewProps,
	paths: AISettingsNavigationPaths,
): AISettingsSidebarNavigationItem[][] =>
	props.permissions.editDeploymentConfig
		? [getDeploymentAISettingsNavigationGroup(props.permissions, paths)]
		: getOrganizationAISettingsNavigationGroups(props, paths);

const getAISettingsNavigation = (
	props: AISettingsSidebarViewProps,
	organizationName: string | null,
): AISettingsSidebarNavigation => {
	const paths = getAISettingsNavigationPaths(
		organizationName,
		props.skillOrganizations ?? [],
	);
	return {
		primary: getPrimaryAISettingsNavigation(props, paths),
		groups: getAISettingsNavigationGroups(props, paths),
	};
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
	canAccessCoderAgents = false,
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
			canAccessCoderAgents,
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
