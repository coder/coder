import { cn } from "cn";
import {
	Link,
	NavLink,
	type To,
	useMatch,
	useSearchParams,
} from "react-router";
import type { Organization } from "#/api/typesGenerated";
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
	/** Organizations whose MCP event settings the user can change. */
	mcpEventOrganizations?: readonly Organization[];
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

/**
 * Scopes the path to the selected organization only when it is one of the
 * given organizations, so the page does not open on an organization it
 * will not show.
 */
const listedOrganizationPath = (
	pathname: string,
	organizations: readonly Organization[],
	organizationName: string | null,
): To =>
	organizationScopedPath(
		pathname,
		organizations.some((organization) => organization.name === organizationName)
			? organizationName
			: null,
	);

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

/**
 * The Models and Coder Agents items. The models pages also open to users
 * who can only read AI Governance models, and the Coder Agents page doesn't.
 */
const ModelNavItems: React.FC<{
	permissions: Permissions;
	organizationName: string | null;
	canAccessOrganizationModels: boolean;
	canAccessCoderAgents?: boolean;
}> = ({
	permissions,
	organizationName,
	canAccessOrganizationModels,
	canAccessCoderAgents,
}) => (
	<>
		{(canAccessAnyChatModelConfig(permissions) ||
			canAccessOrganizationModels) && (
			<ModelsSidebarNavItem
				href={organizationScopedPath("/ai/settings/models", organizationName)}
			/>
		)}
		{(permissions.editDeploymentConfig || canAccessCoderAgents) && (
			<SidebarNavItem
				href={organizationScopedPath(
					"/ai/settings/coder-agents",
					organizationName,
				)}
			>
				Coder Agents
			</SidebarNavItem>
		)}
	</>
);

const MCPEventsNavItem: React.FC<{
	organizations: readonly Organization[];
	organizationName: string | null;
}> = ({ organizations, organizationName }) => {
	if (organizations.length === 0) {
		return null;
	}
	return (
		<SidebarNavItem
			href={listedOrganizationPath(
				"/ai/settings/mcp-events",
				organizations,
				organizationName,
			)}
		>
			MCP events
		</SidebarNavItem>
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
	canAccessCoderAgents,
	canShareOrganizationMCPServers = false,
	canViewOrganizationInstructions,
	skillOrganizations = [],
	mcpEventOrganizations = [],
}) => {
	const [searchParams] = useSearchParams();
	const organizationName = searchParams.get(modelOrganizationSearchParam);
	const spendPath = organizationScopedPath(
		"/ai/settings/spend",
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
	const skillsPath = listedOrganizationPath(
		"/ai/settings/skills",
		skillOrganizations,
		organizationName,
	);

	if (isLoading) {
		return <SidebarSkeleton />;
	}

	return (
		<BaseSidebar>
			<div className="flex flex-col gap-1">
				{permissions.viewDeploymentConfig && (
					<SidebarNavItem href="/ai/settings/governance">
						AI Governance
					</SidebarNavItem>
				)}
				{canViewAISpend && (
					<SidebarNavItem href={spendPath}>Spend</SidebarNavItem>
				)}
				{permissions.viewAIGatewayKeys && (
					<SidebarNavItem href="/ai/settings/gateway-keys">
						AI Gateway keys
					</SidebarNavItem>
				)}
				{permissions.viewAnyAIProviderConfig && (
					<SidebarNavItem href="/ai/settings/providers">
						Providers
					</SidebarNavItem>
				)}
				<ModelNavItems
					permissions={permissions}
					organizationName={organizationName}
					canAccessOrganizationModels={canAccessOrganizationModels}
					canAccessCoderAgents={canAccessCoderAgents}
				/>
				{permissions.editDeploymentConfig && (
					<SubNavGroup>
						<SubNavItem href={mcpServersPath}>MCP servers</SubNavItem>
						{permissions.updateAnyTemplate && (
							<SubNavItem href="/ai/settings/templates">Templates</SubNavItem>
						)}
						<SubNavItem href={instructionsPath}>Instructions</SubNavItem>
						{permissions.viewAnyOrganizationSkills && (
							<SubNavItem href={skillsPath}>Skills</SubNavItem>
						)}
						<SubNavItem href="/ai/settings/lifecycle">Lifecycle</SubNavItem>
					</SubNavGroup>
				)}
				{!permissions.editDeploymentConfig &&
					(permissions.viewAnyMCPServerConfigs ||
						permissions.createAnyMCPServerConfig ||
						permissions.updateAnyMCPServerConfig ||
						permissions.deleteAnyMCPServerConfig ||
						canShareOrganizationMCPServers) && (
						<SubNavGroup>
							<SubNavItem
								href={
									permissions.viewAnyMCPServerConfigs ||
									permissions.updateAnyMCPServerConfig ||
									permissions.deleteAnyMCPServerConfig ||
									canShareOrganizationMCPServers
										? mcpServersPath
										: addMCPServerPath
								}
							>
								MCP servers
							</SubNavItem>
						</SubNavGroup>
					)}
				{!permissions.editDeploymentConfig && permissions.updateAnyTemplate && (
					<SubNavGroup>
						<SubNavItem href="/ai/settings/templates">Templates</SubNavItem>
					</SubNavGroup>
				)}
				{!permissions.editDeploymentConfig &&
					(permissions.viewDeploymentConfig ||
						canViewOrganizationInstructions) && (
						<SubNavGroup>
							<SubNavItem href={instructionsPath}>Instructions</SubNavItem>
						</SubNavGroup>
					)}
				{!permissions.editDeploymentConfig &&
					permissions.viewAnyOrganizationSkills && (
						<SubNavGroup>
							<SubNavItem href={skillsPath}>Skills</SubNavItem>
						</SubNavGroup>
					)}
				<MCPEventsNavItem
					organizations={mcpEventOrganizations}
					organizationName={organizationName}
				/>
			</div>
		</BaseSidebar>
	);
};

export default AISettingsSidebarView;
