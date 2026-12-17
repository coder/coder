import { lazy, Suspense } from "react";
import {
	createBrowserRouter,
	createRoutesFromChildren,
	Navigate,
	Outlet,
	Route,
	ScrollRestoration,
	useParams,
} from "react-router";
import { encodePathSegment } from "./api/api";
import { GlobalErrorBoundary } from "./components/ErrorBoundary/GlobalErrorBoundary";
import { Loader } from "./components/Loader/Loader";
import { RequireAuth } from "./contexts/auth/RequireAuth";
import { DashboardLayout } from "./modules/dashboard/DashboardLayout";
import { openChatListFirst } from "./pages/AgentsPage/utils/notificationWindow";
import { AISettingsIndexRedirect } from "./pages/AISettingsPage/AISettingsIndexRedirect";
import { ModelDefaultsRedirect } from "./pages/AISettingsPage/ModelsPage/ModelDefaultsRedirect";
import AuditPage from "./pages/AuditPage/AuditPage";
import ConnectionLogPage from "./pages/ConnectionLogPage/ConnectionLogPage";
import { HealthLayout } from "./pages/HealthPage/HealthLayout";
import LoginOAuthDevicePage from "./pages/LoginOAuthDevicePage/LoginOAuthDevicePage";
import LoginPage from "./pages/LoginPage/LoginPage";
import { SetupPage } from "./pages/SetupPage/SetupPage";
import { TemplateLayout } from "./pages/TemplatePage/TemplateLayout";
import { TemplateRedirectController } from "./pages/TemplatePage/TemplateRedirectController";
import { TemplateSettingsLayout } from "./pages/TemplateSettingsPage/TemplateSettingsLayout";
import TemplatesPage from "./pages/TemplatesPage/TemplatesPage";
import UserSettingsLayout from "./pages/UserSettingsPage/Layout";
import UsersPage from "./pages/UsersPage/UsersPage";
import { WorkspaceSettingsLayout } from "./pages/WorkspaceSettingsPage/WorkspaceSettingsLayout";
import WorkspacesPage from "./pages/WorkspacesPage/WorkspacesPage";

// Lazy load pages
// - Pages that are secondary, not in the main navigation or not usually accessed
// - Pages that use heavy dependencies like charts or time libraries
const NotFoundPage = lazy(() => import("./pages/NotFoundPage/NotFoundPage"));
const DeploymentSettingsLayout = lazy(
	() => import("./modules/management/DeploymentSettingsLayout"),
);
const DeploymentConfigProvider = lazy(
	() => import("./modules/management/DeploymentConfigProvider"),
);
const OrganizationSidebarLayout = lazy(
	() => import("./modules/management/OrganizationSidebarLayout"),
);
const OrganizationSettingsLayout = lazy(
	() => import("./modules/management/OrganizationSettingsLayout"),
);
const CliAuthPage = lazy(() => import("./pages/CliAuthPage/CliAuthPage"));
const CliInstallPage = lazy(
	() => import("./pages/CliInstallPage/CliInstallPage"),
);
const AccountPage = lazy(
	() => import("./pages/UserSettingsPage/AccountPage/AccountPage"),
);
const AppearancePage = lazy(
	() => import("./pages/UserSettingsPage/AppearancePage/AppearancePage"),
);
const SchedulePage = lazy(
	() => import("./pages/UserSettingsPage/SchedulePage/SchedulePage"),
);
const SecurityPage = lazy(
	() => import("./pages/UserSettingsPage/SecurityPage/SecurityPage"),
);
const SSHKeysPage = lazy(
	() => import("./pages/UserSettingsPage/SSHKeysPage/SSHKeysPage"),
);
const TokensPage = lazy(
	() => import("./pages/UserSettingsPage/TokensPage/TokensPage"),
);
const SecretsPage = lazy(
	() => import("./pages/UserSettingsPage/SecretsPage/SecretsPage"),
);
const WorkspaceProxyPage = lazy(
	() =>
		import("./pages/UserSettingsPage/WorkspaceProxyPage/WorkspaceProxyPage"),
);
const CreateUserPage = lazy(
	() => import("./pages/CreateUserPage/CreateUserPage"),
);
const EditUserPage = lazy(() => import("./pages/EditUserPage/EditUserPage"));
const WorkspaceBuildPage = lazy(
	() => import("./pages/WorkspaceBuildPage/WorkspaceBuildPage"),
);
const WorkspacePage = lazy(() => import("./pages/WorkspacePage/WorkspacePage"));
const WorkspaceSchedulePage = lazy(
	() =>
		import(
			"./pages/WorkspaceSettingsPage/WorkspaceSchedulePage/WorkspaceSchedulePage"
		),
);
const WorkspaceParametersPage = lazy(
	() =>
		import(
			"./pages/WorkspaceSettingsPage/WorkspaceParametersPage/WorkspaceParametersPage"
		),
);
const WorkspaceSharingPage = lazy(
	() =>
		import(
			"./pages/WorkspaceSettingsPage/WorkspaceSharingPage/WorkspaceSharingPage"
		),
);
const TerminalPage = lazy(() => import("./pages/TerminalPage/TerminalPage"));
const TemplatePermissionsPage = lazy(
	() =>
		import(
			"./pages/TemplateSettingsPage/TemplatePermissionsPage/TemplatePermissionsPage"
		),
);
const TemplateResourcesPage = lazy(
	() =>
		import("./pages/TemplatePage/TemplateResourcesPage/TemplateResourcesPage"),
);
const CreateWorkspacePage = lazy(
	() => import("./pages/CreateWorkspacePage/CreateWorkspacePage"),
);
const OverviewPage = lazy(
	() => import("./pages/DeploymentSettingsPage/OverviewPage/OverviewPage"),
);
const SecuritySettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/SecuritySettingsPage/SecuritySettingsPage"
		),
);
const AppearanceSettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/AppearanceSettingsPage/AppearanceSettingsPage"
		),
);
const UserAuthSettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/UserAuthSettingsPage/UserAuthSettingsPage"
		),
);
const ExternalAuthSettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/ExternalAuthSettingsPage/ExternalAuthSettingsPage"
		),
);
const OAuth2AppsSettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/OAuth2AppsSettingsPage/OAuth2AppsSettingsPage"
		),
);
const EditOAuth2AppPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/OAuth2AppsSettingsPage/EditOAuth2AppPage"
		),
);
const CreateOAuth2AppPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/OAuth2AppsSettingsPage/CreateOAuth2AppPage"
		),
);
const NetworkSettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/NetworkSettingsPage/NetworkSettingsPage"
		),
);
const ObservabilitySettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/ObservabilitySettingsPage/ObservabilitySettingsPage"
		),
);
const AIGovernanceSettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/AIGovernanceSettingsPage/AIGovernanceSettingsPage"
		),
);
const ExternalAuthPage = lazy(
	() => import("./pages/ExternalAuthPage/ExternalAuthPage"),
);
const UserExternalAuthSettingsPage = lazy(
	() => import("./pages/UserSettingsPage/ExternalAuthPage/ExternalAuthPage"),
);
const UserOAuth2ProviderSettingsPage = lazy(
	() =>
		import("./pages/UserSettingsPage/OAuth2ProviderPage/OAuth2ProviderPage"),
);
const TemplateVersionPage = lazy(
	() => import("./pages/TemplateVersionPage/TemplateVersionPage"),
);
const TemplateVersionEditorPage = lazy(
	() => import("./pages/TemplateVersionEditorPage/TemplateVersionEditorPage"),
);
const CreateTemplateGalleryPage = lazy(
	() => import("./pages/CreateTemplateGalleryPage/CreateTemplateGalleryPage"),
);
const StarterTemplatePage = lazy(
	() => import("./pages/StarterTemplatePage/StarterTemplatePage"),
);
const CreateTemplatePage = lazy(
	() => import("./pages/CreateTemplatePage/CreateTemplatePage"),
);
const TemplateBuilderPage = lazy(
	() => import("./pages/TemplateBuilder/TemplateBuilderPage"),
);
const TemplateVariablesPage = lazy(
	() =>
		import(
			"./pages/TemplateSettingsPage/TemplateVariablesPage/TemplateVariablesPage"
		),
);
const WorkspaceSettingsPage = lazy(
	() => import("./pages/WorkspaceSettingsPage/WorkspaceSettingsPage"),
);
const CreateTokenPage = lazy(
	() => import("./pages/CreateTokenPage/CreateTokenPage"),
);
const TemplateDocsPage = lazy(
	() => import("./pages/TemplatePage/TemplateDocsPage/TemplateDocsPage"),
);
const TemplateFilesPage = lazy(
	() => import("./pages/TemplatePage/TemplateFilesPage/TemplateFilesPage"),
);
const TemplateVersionsPage = lazy(
	() =>
		import("./pages/TemplatePage/TemplateVersionsPage/TemplateVersionsPage"),
);
const TemplateSchedulePage = lazy(
	() =>
		import(
			"./pages/TemplateSettingsPage/TemplateSchedulePage/TemplateSchedulePage"
		),
);
const TemplateParametersPage = lazy(
	() =>
		import(
			"./pages/TemplateSettingsPage/TemplateParametersPage/TemplateParametersPage"
		),
);
const TemplateSettingsPage = lazy(
	() =>
		import(
			"./pages/TemplateSettingsPage/TemplateGeneralSettingsPage/TemplateSettingsPage"
		),
);
const TemplateFoundationPage = lazy(
	() =>
		import(
			"./pages/TemplateSettingsPage/TemplateFoundationPage/TemplateFoundationPage"
		),
);
const LicensesSettingsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/LicensesSettingsPage/LicensesSettingsPage"
		),
);
const AddNewLicensePage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/LicensesSettingsPage/AddNewLicensePage"
		),
);
const OrganizationRedirect = lazy(
	() => import("./pages/OrganizationSettingsPage/OrganizationRedirect"),
);

const CreateOrganizationPage = lazy(
	() => import("./pages/OrganizationSettingsPage/CreateOrganizationPage"),
);
const OrganizationSettingsPage = lazy(
	() => import("./pages/OrganizationSettingsPage/OrganizationSettingsPage"),
);
const GroupsPageProvider = lazy(
	() => import("./pages/GroupsPage/GroupsPageProvider"),
);
const GroupsPage = lazy(() => import("./pages/GroupsPage/GroupsPage"));
const CreateGroupPage = lazy(
	() => import("./pages/GroupsPage/CreateGroupPage"),
);
const GroupPage = lazy(() => import("./pages/GroupsPage/GroupPage"));
const GroupMembersPage = lazy(
	() => import("./pages/GroupsPage/GroupMembersPage"),
);
const GroupSettingsPage = lazy(
	() => import("./pages/GroupsPage/GroupSettingsPage"),
);
const OrganizationMembersPage = lazy(
	() => import("./pages/OrganizationSettingsPage/OrganizationMembersPage"),
);
const OrganizationCustomRolesPage = lazy(
	() =>
		import("./pages/OrganizationSettingsPage/CustomRolesPage/CustomRolesPage"),
);
const OrganizationIdPSyncPage = lazy(
	() => import("./pages/OrganizationSettingsPage/IdpSyncPage/IdpSyncPage"),
);
const CreateEditRolePage = lazy(
	() =>
		import(
			"./pages/OrganizationSettingsPage/CustomRolesPage/CreateEditRolePage"
		),
);
const ProvisionersPage = lazy(
	() =>
		import(
			"./pages/OrganizationSettingsPage/OrganizationProvisionersPage/OrganizationProvisionersPage"
		),
);
const TemplateEmbedPage = lazy(
	() => import("./pages/TemplatePage/TemplateEmbedPage/TemplateEmbedPage"),
);
const TemplateInsightsPage = lazy(
	() =>
		import("./pages/TemplatePage/TemplateInsightsPage/TemplateInsightsPage"),
);
const RequireFoundations = lazy(
	() => import("./modules/foundations/RequireFoundations"),
);
const FoundationsPage = lazy(
	() => import("./pages/FoundationsPage/FoundationsPage"),
);
const CreateFoundationPage = lazy(
	() => import("./pages/CreateFoundationPage/CreateFoundationPage"),
);
const FoundationLayout = lazy(
	() => import("./pages/FoundationPage/FoundationLayout"),
);
const FoundationOverviewPage = lazy(
	() =>
		import(
			"./pages/FoundationPage/FoundationOverviewPage/FoundationOverviewPage"
		),
);
const FoundationFilesPage = lazy(
	() =>
		import("./pages/FoundationPage/FoundationFilesPage/FoundationFilesPage"),
);
const FoundationFilesEditPage = lazy(
	() =>
		import(
			"./pages/FoundationPage/FoundationFilesPage/FoundationFilesEditPage"
		),
);
const FoundationVersionsPage = lazy(
	() =>
		import(
			"./pages/FoundationPage/FoundationVersionsPage/FoundationVersionsPage"
		),
);
const FoundationSettingsPage = lazy(
	() =>
		import(
			"./pages/FoundationPage/FoundationSettingsPage/FoundationSettingsPage"
		),
);
const FoundationBuildsPage = lazy(
	() =>
		import("./pages/FoundationPage/FoundationBuildsPage/FoundationBuildsPage"),
);
const FoundationBuildPage = lazy(
	() =>
		import("./pages/FoundationPage/FoundationBuildPage/FoundationBuildPage"),
);
const TemplatePrebuildsPage = lazy(
	() =>
		import("./pages/TemplatePage/TemplatePrebuildsPage/TemplatePrebuildsPage"),
);
const PremiumPage = lazy(
	() => import("./pages/DeploymentSettingsPage/PremiumPage/PremiumPage"),
);
const IconsPage = lazy(() => import("./pages/IconsPage/IconsPage"));
const AccessURLPage = lazy(() => import("./pages/HealthPage/AccessURLPage"));
const DatabasePage = lazy(() => import("./pages/HealthPage/DatabasePage"));
const PubsubPage = lazy(() => import("./pages/HealthPage/PubsubPage"));
const DERPPage = lazy(() => import("./pages/HealthPage/DERPPage"));
const DERPRegionPage = lazy(() => import("./pages/HealthPage/DERPRegionPage"));
const WebsocketPage = lazy(() => import("./pages/HealthPage/WebsocketPage"));
const WorkspaceProxyHealthPage = lazy(
	() => import("./pages/HealthPage/WorkspaceProxyPage"),
);
const ProvisionerDaemonsHealthPage = lazy(
	() => import("./pages/HealthPage/ProvisionerDaemonsPage"),
);
const UserNotificationsPage = lazy(
	() => import("./pages/UserSettingsPage/NotificationsPage/NotificationsPage"),
);
const DeploymentNotificationsPage = lazy(
	() =>
		import(
			"./pages/DeploymentSettingsPage/NotificationsPage/NotificationsPage"
		),
);
const RequestOTPPage = lazy(
	() => import("./pages/ResetPasswordPage/RequestOTPPage"),
);
const ChangePasswordPage = lazy(
	() => import("./pages/ResetPasswordPage/ChangePasswordPage"),
);
const IdpOrgSyncPage = lazy(
	() => import("./pages/DeploymentSettingsPage/IdpOrgSyncPage/IdpOrgSyncPage"),
);
const ProvisionerKeysPage = lazy(
	() =>
		import(
			"./pages/OrganizationSettingsPage/OrganizationProvisionerKeysPage/OrganizationProvisionerKeysPage"
		),
);
const ProvisionerJobsPage = lazy(
	() =>
		import(
			"./pages/OrganizationSettingsPage/OrganizationProvisionerJobsPage/OrganizationProvisionerJobsPage"
		),
);
const AgentsPageLayout = lazy(
	() => import("./pages/AgentsPage/AgentsPageLayout"),
);
const AgentChatPage = lazy(
	() => import("./pages/AgentsPage/AgentChatPage/AgentChatPage"),
);
const AgentEmbedPage = lazy(
	() => import("./pages/AgentsPage/AgentEmbedPage/AgentEmbedPage"),
);
const DesktopPopoutPage = lazy(
	() => import("./pages/AgentsPage/DesktopPopoutPage/DesktopPopoutPage"),
);
const AgentCreatePage = lazy(
	() => import("./pages/AgentsPage/AgentCreatePage/AgentCreatePage"),
);
const ProjectsPage = lazy(
	() => import("./pages/AgentsPage/ProjectsPage/ProjectsPage"),
);
const AgentSettingsLayout = lazy(
	() => import("./pages/AgentsPage/AgentSettingsPage/AgentSettingsLayout"),
);
const AgentSettingsGeneralPage = lazy(
	() =>
		import(
			"./pages/AgentsPage/AgentSettingsPage/AgentSettingsGeneralPage/AgentSettingsGeneralPage"
		),
);
const AgentSettingsCompactionPage = lazy(
	() =>
		import(
			"./pages/AgentsPage/AgentSettingsPage/AgentSettingsCompactionPage/AgentSettingsCompactionPage"
		),
);

const AISettingsLifecyclePage = lazy(
	() => import("./pages/AISettingsPage/LifecyclePage/LifecyclePage"),
);
const CoderAgentsPage = lazy(
	() => import("./pages/AISettingsPage/CoderAgentsPage/CoderAgentsPage"),
);
const AgentSettingsUserAgentsPage = lazy(
	() =>
		import(
			"./pages/AgentsPage/AgentSettingsPage/AgentSettingsUserAgentsPage/AgentSettingsUserAgentsPage"
		),
);
const AgentSettingsSkillsPage = lazy(
	() =>
		import(
			"./pages/AgentsPage/AgentSettingsPage/AgentSettingsSkillsPage/AgentSettingsSkillsPage"
		),
);
const AgentSettingsMCPConnectionsPage = lazy(
	() =>
		import(
			"./pages/AgentsPage/AgentSettingsPage/AgentSettingsMCPConnectionsPage/AgentSettingsMCPConnectionsPage"
		),
);
const AgentSettingsAPIKeysPage = lazy(
	() =>
		import(
			"./pages/AgentsPage/AgentSettingsPage/AgentSettingsAPIKeysPage/AgentSettingsAPIKeysPage"
		),
);

import {
	AgentChatPageSkeleton,
	AgentsPageLayoutSkeleton,
} from "./pages/AgentsPage/components/AgentsSkeletons";
import { EmbedContext } from "./pages/AgentsPage/components/EmbedContext";

const CoderCupPage = lazy(() => import("./pages/CoderCupPage/CoderCupPage"));
const AIBridgeLayout = lazy(
	() => import("./pages/AIBridgePage/AIBridgeLayout"),
);
const AIBridgeSessionsLayout = lazy(
	() => import("./pages/AIBridgePage/AIBridgeSessionsLayout"),
);

const AIBridgeListSessionsPage = lazy(
	() => import("./pages/AIBridgePage/ListSessionsPage/ListSessionsPage"),
);
const AIBridgeSessionThreadsPage = lazy(
	() => import("./pages/AIBridgePage/SessionThreadsPage/SessionThreadsPage"),
);

const AISettingsLayout = lazy(
	() => import("./pages/AISettingsPage/AISettingsLayout"),
);
const AISettingsProvidersPage = lazy(
	() => import("./pages/AISettingsPage/ProvidersPage/ProvidersPage"),
);
const AISettingsUpdateProviderPage = lazy(
	() =>
		import(
			"./pages/AISettingsPage/ProvidersPage/UpdateProviderPage/UpdateProviderPage"
		),
);
const AISettingsAddProviderPage = lazy(
	() =>
		import(
			"./pages/AISettingsPage/ProvidersPage/AddProviderPage/AddProviderPage"
		),
);
const AISettingsGatewayKeysPage = lazy(
	() => import("./pages/AISettingsPage/GatewayKeysPage/GatewayKeysPage"),
);
const AISettingsSpendPage = lazy(
	() => import("./pages/AISettingsPage/AISpendPage/AISpendPage"),
);
const AISettingsModelsPage = lazy(
	() => import("./pages/AISettingsPage/ModelsPage/ModelsPage"),
);
const AISettingsOrganizationModelsLayout = lazy(
	() => import("./pages/AISettingsPage/ModelsPage/OrganizationModelsLayout"),
);
const AISettingsInstructionsPage = lazy(
	() => import("./pages/AISettingsPage/InstructionsPage/InstructionsPage"),
);
const AISettingsTemplatesPage = lazy(
	() => import("./pages/AISettingsPage/TemplatesPage/TemplatesPage"),
);
const AISettingsAddModelPage = lazy(
	() => import("./pages/AISettingsPage/ModelsPage/AddModelPage/AddModelPage"),
);
const AISettingsUpdateModelPage = lazy(
	() =>
		import("./pages/AISettingsPage/ModelsPage/UpdateModelPage/UpdateModelPage"),
);
const AISettingsMCPServersPage = lazy(
	() => import("./pages/AISettingsPage/MCPServersPage/MCPServersPage"),
);
const AISettingsAddMCPServerPage = lazy(
	() =>
		import(
			"./pages/AISettingsPage/MCPServersPage/AddMCPServerPage/AddMCPServerPage"
		),
);
const AISettingsUpdateMCPServerPage = lazy(
	() =>
		import(
			"./pages/AISettingsPage/MCPServersPage/UpdateMCPServerPage/UpdateMCPServerPage"
		),
);

const AISettingsSkillsPage = lazy(
	() => import("./pages/AISettingsPage/SkillsPage/SkillsPage"),
);

const GlobalLayout = () => {
	return (
		<Suspense fallback={<Loader fullscreen />}>
			<Outlet />
			<ScrollRestoration />
		</Suspense>
	);
};

const templateRouter = () => {
	return (
		<Route path=":template">
			<Route element={<TemplateRedirectController />}>
				<Route element={<TemplateLayout />}>
					<Route index element={<Navigate to="docs" replace />} />
					<Route path="docs" element={<TemplateDocsPage />} />
					<Route path="files" element={<TemplateFilesPage />} />
					<Route path="resources" element={<TemplateResourcesPage />} />
					<Route path="versions" element={<TemplateVersionsPage />} />
					<Route path="embed" element={<TemplateEmbedPage />} />
					<Route path="insights" element={<TemplateInsightsPage />} />
					<Route path="prebuilds" element={<TemplatePrebuildsPage />} />
				</Route>

				<Route path="workspace" element={<CreateWorkspacePage />} />

				<Route path="settings" element={<TemplateSettingsLayout />}>
					<Route index element={<TemplateSettingsPage />} />
					<Route path="permissions" element={<TemplatePermissionsPage />} />
					<Route path="variables" element={<TemplateVariablesPage />} />
					<Route path="parameters" element={<TemplateParametersPage />} />
					<Route path="schedule" element={<TemplateSchedulePage />} />
					<Route path="foundation" element={<TemplateFoundationPage />} />
				</Route>

				<Route path="versions">
					<Route path=":version">
						<Route index element={<TemplateVersionPage />} />
					</Route>
				</Route>
			</Route>
		</Route>
	);
};

const groupsRouter = () => {
	return (
		<Route path="groups">
			<Route element={<GroupsPageProvider />}>
				<Route index element={<GroupsPage />} />

				<Route path="create" element={<CreateGroupPage />} />
				<Route path=":groupName" element={<GroupPage />}>
					<Route index element={<GroupMembersPage />} />
					<Route path="settings" element={<GroupSettingsPage />} />
				</Route>
			</Route>
		</Route>
	);
};

/** Redirect /aibridge/sessions/:sessionId to /ai-gateway/sessions/:sessionId. */
const RedirectAIBridgeSession = () => {
	const { sessionId } = useParams() as { sessionId: string };
	return (
		<Navigate
			to={`/ai-gateway/sessions/${encodePathSegment(sessionId)}`}
			replace
		/>
	);
};

openChatListFirst();

export const router = createBrowserRouter(
	createRoutesFromChildren(
		<Route element={<GlobalLayout />} errorElement={<GlobalErrorBoundary />}>
			<Route path="login" element={<LoginPage />} />
			<Route path="login/device" element={<LoginOAuthDevicePage />} />
			<Route path="setup" element={<SetupPage />} />
			<Route path="reset-password">
				<Route index element={<RequestOTPPage />} />
				<Route path="change" element={<ChangePasswordPage />} />
			</Route>

			{/* Dashboard routes */}
			<Route element={<RequireAuth />}>
				<Route element={<DashboardLayout />}>
					<Route index element={<Navigate to="/workspaces" replace />} />

					<Route
						path="/external-auth/:provider"
						element={<ExternalAuthPage />}
					/>

					<Route path="/workspaces" element={<WorkspacesPage />} />

					<Route path="/starter-templates">
						<Route index element={<CreateTemplateGalleryPage />} />
						<Route path=":exampleId" element={<StarterTemplatePage />} />
					</Route>

					<Route path="/templates">
						<Route index element={<TemplatesPage />} />
						<Route path="new">
							<Route index element={<CreateTemplatePage />} />
							<Route path="builder" element={<TemplateBuilderPage />} />
						</Route>
						<Route path=":organization">{templateRouter()}</Route>
						{templateRouter()}
					</Route>

					<Route path="/foundations" element={<RequireFoundations />}>
						<Route index element={<FoundationsPage />} />
						<Route path="new" element={<CreateFoundationPage />} />
						<Route
							path=":organization/:foundation"
							element={<FoundationLayout />}
						>
							<Route index element={<FoundationOverviewPage />} />
							<Route path="files">
								<Route index element={<FoundationFilesPage />} />
								<Route path="edit" element={<FoundationFilesEditPage />} />
							</Route>
							<Route path="versions" element={<FoundationVersionsPage />} />
							<Route path="builds" element={<FoundationBuildsPage />} />
							<Route
								path="builds/:buildNumber"
								element={<FoundationBuildPage />}
							/>
							<Route path="settings" element={<FoundationSettingsPage />} />
						</Route>
					</Route>

					<Route
						path="/users/*"
						element={<Navigate to="/deployment/users" replace />}
					/>

					<Route
						path="/groups/*"
						element={<Navigate to="/deployment/groups" replace />}
					/>

					<Route path="/audit" element={<AuditPage />} />

					<Route path="/connectionlog" element={<ConnectionLogPage />} />

					<Route path="/organizations" element={<OrganizationSettingsLayout />}>
						<Route path="new" element={<CreateOrganizationPage />} />

						{/* General settings for the default org can omit the organization name */}
						<Route index element={<OrganizationRedirect />} />

						<Route path=":organization" element={<OrganizationSidebarLayout />}>
							<Route index element={<OrganizationMembersPage />} />
							{groupsRouter()}
							<Route path="roles">
								<Route index element={<OrganizationCustomRolesPage />} />
								<Route path="create" element={<CreateEditRolePage />} />
								<Route path=":roleName" element={<CreateEditRolePage />} />
							</Route>
							<Route path="provisioners" element={<ProvisionersPage />} />
							<Route
								path="provisioner-jobs"
								element={<ProvisionerJobsPage />}
							/>
							<Route
								path="provisioner-keys"
								element={<ProvisionerKeysPage />}
							/>
							<Route path="idp-sync" element={<OrganizationIdPSyncPage />} />
							<Route path="settings" element={<OrganizationSettingsPage />} />
						</Route>
					</Route>

					<Route path="/deployment" element={<DeploymentSettingsLayout />}>
						<Route element={<DeploymentConfigProvider />}>
							<Route path="overview" element={<OverviewPage />} />
							<Route path="security" element={<SecuritySettingsPage />} />
							<Route
								path="observability"
								element={<ObservabilitySettingsPage />}
							/>

							<Route path="network" element={<NetworkSettingsPage />} />
							<Route path="userauth" element={<UserAuthSettingsPage />} />
							<Route
								path="external-auth"
								element={<ExternalAuthSettingsPage />}
							/>

							<Route
								path="notifications"
								element={<DeploymentNotificationsPage />}
							/>
						</Route>

						<Route path="licenses">
							<Route index element={<LicensesSettingsPage />} />
							<Route path="add" element={<AddNewLicensePage />} />
						</Route>
						<Route path="appearance" element={<AppearanceSettingsPage />} />
						<Route path="workspace-proxies" element={<WorkspaceProxyPage />} />
						<Route path="oauth2-provider">
							<Route index element={<NotFoundPage />} />
							<Route path="apps">
								<Route index element={<OAuth2AppsSettingsPage />} />
								<Route path="add" element={<CreateOAuth2AppPage />} />
								<Route path=":appId" element={<EditOAuth2AppPage />} />
							</Route>
						</Route>

						<Route path="users">
							<Route index element={<UsersPage />} />
							<Route path="create" element={<CreateUserPage />} />
							<Route path=":user" element={<EditUserPage />} />
						</Route>

						{groupsRouter()}

						<Route path="idp-org-sync" element={<IdpOrgSyncPage />} />
						<Route path="premium" element={<PremiumPage />} />
					</Route>

					<Route path="/settings" element={<UserSettingsLayout />}>
						<Route path="account" element={<AccountPage />} />
						<Route path="appearance" element={<AppearancePage />} />
						<Route path="schedule" element={<SchedulePage />} />
						<Route path="security" element={<SecurityPage />} />
						<Route path="ssh-keys" element={<SSHKeysPage />} />
						<Route
							path="external-auth"
							element={<UserExternalAuthSettingsPage />}
						/>
						<Route
							path="oauth2-provider"
							element={<UserOAuth2ProviderSettingsPage />}
						/>
						<Route path="tokens">
							<Route index element={<TokensPage />} />
							<Route path="new" element={<CreateTokenPage />} />
						</Route>
						<Route path="secrets" element={<SecretsPage />} />
						<Route path="notifications" element={<UserNotificationsPage />} />
					</Route>

					{/* In order for the 404 page to work properly the routes that start with
              top level parameter must be fully qualified. */}
					<Route path="/:username/:workspace">
						<Route index element={<WorkspacePage />} />
						<Route
							path="builds/:buildNumber"
							element={<WorkspaceBuildPage />}
						/>
						<Route path="settings" element={<WorkspaceSettingsLayout />}>
							<Route index element={<WorkspaceSettingsPage />} />
							<Route path="parameters" element={<WorkspaceParametersPage />} />
							<Route path="schedule" element={<WorkspaceSchedulePage />} />
							<Route path="sharing" element={<WorkspaceSharingPage />} />
						</Route>
					</Route>

					<Route path="/ai-gateway" element={<AIBridgeLayout />}>
						<Route
							index
							element={<Navigate to="/ai-gateway/sessions" replace />}
						/>
					</Route>

					<Route
						path="/ai-gateway/sessions"
						element={<AIBridgeSessionsLayout />}
					>
						<Route index element={<AIBridgeListSessionsPage />} />
						<Route path=":sessionId" element={<AIBridgeSessionThreadsPage />} />
					</Route>

					{/* Legacy /aibridge routes redirect to /ai-gateway */}
					<Route
						path="/aibridge"
						element={<Navigate to="/ai-gateway" replace />}
					/>
					<Route
						path="/aibridge/sessions"
						element={<Navigate to="/ai-gateway/sessions" replace />}
					/>
					<Route
						path="/aibridge/sessions/:sessionId"
						element={<RedirectAIBridgeSession />}
					/>

					<Route path="/ai/settings" element={<AISettingsLayout />}>
						<Route element={<DeploymentConfigProvider />}>
							<Route path="governance" element={<AIGovernanceSettingsPage />} />
						</Route>
						<Route
							path="gateway-keys"
							element={<AISettingsGatewayKeysPage />}
						/>
						<Route path="spend" element={<AISettingsSpendPage />} />
						<Route index element={<AISettingsIndexRedirect />} />
						<Route path="models/defaults" element={<ModelDefaultsRedirect />} />
						<Route
							path="models"
							element={<AISettingsOrganizationModelsLayout />}
						>
							<Route index element={<AISettingsModelsPage />} />
							<Route path="add" element={<AISettingsAddModelPage />} />
							<Route path=":modelId" element={<AISettingsUpdateModelPage />} />
						</Route>
						<Route
							path="instructions"
							element={<AISettingsInstructionsPage />}
						/>
						<Route path="lifecycle" element={<AISettingsLifecyclePage />} />
						<Route path="coder-agents" element={<CoderAgentsPage />} />
						<Route path="templates" element={<AISettingsTemplatesPage />} />
						<Route path="mcp-servers" element={<AISettingsMCPServersPage />} />
						<Route
							path="mcp-servers/add"
							element={<AISettingsAddMCPServerPage />}
						/>
						<Route
							path="mcp-servers/:serverId"
							element={<AISettingsUpdateMCPServerPage />}
						/>
						<Route path="skills" element={<AISettingsSkillsPage />} />
						<Route path="providers" element={<AISettingsProvidersPage />} />
						<Route
							path="providers/add"
							element={<AISettingsAddProviderPage />}
						/>
						<Route
							path="providers/:providerId"
							element={<AISettingsUpdateProviderPage />}
						/>
					</Route>

					<Route path="/health" element={<HealthLayout />}>
						<Route index element={<Navigate to="access-url" replace />} />
						<Route path="access-url" element={<AccessURLPage />} />
						<Route path="database" element={<DatabasePage />} />
						<Route path="pubsub" element={<PubsubPage />} />
						<Route path="derp" element={<DERPPage />} />
						<Route path="derp/regions/:regionId" element={<DERPRegionPage />} />
						<Route path="websocket" element={<WebsocketPage />} />
						<Route
							path="workspace-proxy"
							element={<WorkspaceProxyHealthPage />}
						/>
						<Route
							path="provisioner-daemons"
							element={<ProvisionerDaemonsHealthPage />}
						/>
					</Route>

					<Route path="/install" element={<CliInstallPage />} />

					{/* Using path="*"" means "match anything", so this route
              acts like a catch-all for URLs that we don't have explicit
              routes for. */}
					<Route path="*" element={<NotFoundPage />} />
				</Route>

				{/* Pages that don't have the dashboard layout */}
				<Route
					path="/templates/:template/versions/:version/edit"
					element={<TemplateVersionEditorPage />}
				/>
				<Route
					path="/templates/:organization/:template/versions/:version/edit"
					element={<TemplateVersionEditorPage />}
				/>
				<Route
					path="/:username/:workspace/terminal"
					element={<TerminalPage />}
				/>
				<Route path="/cli-auth" element={<CliAuthPage />} />
				<Route path="/coder-cup" element={<CoderCupPage />} />
				<Route path="/icons" element={<IconsPage />} />
				<Route
					path="/agents"
					element={
						<Suspense fallback={<AgentsPageLayoutSkeleton />}>
							<AgentsPageLayout />
						</Suspense>
					}
				>
					<Route index element={<AgentCreatePage />} />
					<Route path="settings" element={<AgentSettingsLayout />}>
						<Route index element={<AgentSettingsGeneralPage />} />
						<Route path="general" element={<AgentSettingsGeneralPage />} />
						<Route
							path="compaction"
							element={<AgentSettingsCompactionPage />}
						/>
						<Route
							path="instructions"
							element={<Navigate to="/ai/settings/instructions" replace />}
						/>
						<Route
							path="lifecycle"
							element={<Navigate to="/ai/settings/lifecycle" replace />}
						/>
						<Route
							path="user-agents"
							element={<AgentSettingsUserAgentsPage />}
						/>
						<Route path="skills" element={<AgentSettingsSkillsPage />} />
						<Route
							path="mcp-connections"
							element={<AgentSettingsMCPConnectionsPage />}
						/>
						<Route
							path="personal-skills"
							element={<Navigate to="/agents/settings/skills" replace />}
						/>
						<Route
							path="admin"
							element={<Navigate to="/ai/settings/coder-agents" replace />}
						/>
						<Route
							path="agents"
							element={<Navigate to="/ai/settings/coder-agents" replace />}
						/>
						<Route
							path="coder-agents"
							element={<Navigate to="/ai/settings/coder-agents" replace />}
						/>
						<Route
							path="experiments"
							element={<Navigate to="/ai/settings/coder-agents" replace />}
						/>
						<Route path="api-keys" element={<AgentSettingsAPIKeysPage />} />
						<Route
							path="providers"
							element={<Navigate to="/ai/settings/providers" replace />}
						/>
						<Route
							path="models"
							element={<Navigate to="/ai/settings/models" replace />}
						/>
						<Route
							path="mcp-servers"
							element={<Navigate to="/ai/settings/mcp-servers" replace />}
						/>
						<Route
							path="templates"
							element={<Navigate to="/ai/settings/templates" replace />}
						/>
					</Route>
					<Route path="projects" element={<ProjectsPage />} />
					<Route path="projects/:projectId" element={<AgentCreatePage />} />
					<Route
						path=":agentId"
						element={
							<Suspense fallback={<AgentChatPageSkeleton />}>
								<AgentChatPage />
							</Suspense>
						}
					/>
				</Route>
				<Route
					path="/agents/:agentId/desktop"
					element={
						<Suspense
							fallback={
								<div className="flex h-screen w-screen items-center justify-center" />
							}
						>
							<DesktopPopoutPage />
						</Suspense>
					}
				/>
			</Route>

			<Route
				path="/agents/:agentId/embed"
				element={
					<EmbedContext value={{ isEmbedded: true }}>
						<Suspense fallback={<AgentChatPageSkeleton />}>
							<AgentEmbedPage />
						</Suspense>
					</EmbedContext>
				}
			>
				<Route
					index
					element={
						<Suspense fallback={<AgentChatPageSkeleton />}>
							<AgentChatPage />
						</Suspense>
					}
				/>
			</Route>
		</Route>,
	),
);
