import { BlocksIcon, HistoryIcon } from "lucide-react";
import { Toolbar } from "radix-ui";
import { useId, useRef } from "react";
import type * as TypesGen from "#/api/typesGenerated";
import { SidebarIconButton } from "#/components/FullPageLayout/Sidebar";
import { useSearchParamsKey } from "#/hooks/useSearchParamsKey";
import { linkToTemplate, useLinks } from "#/modules/navigation";
import { ProvisionerStatusAlert } from "#/modules/provisioners/ProvisionerStatusAlert";
import { AgentRow } from "#/modules/resources/AgentRow";
import { WorkspaceTimings } from "#/modules/workspaces/WorkspaceTiming/WorkspaceTimings";
import type { WorkspacePermissions } from "../../modules/workspaces/permissions";
import { HistorySidebar } from "./HistorySidebar";
import { ResourceMetadata } from "./ResourceMetadata";
import { ResourcesSidebar } from "./ResourcesSidebar";
import { resourceOptionValue, useResourcesNav } from "./useResourcesNav";
import { WorkspaceBuildFailedAlert } from "./WorkspaceBuildFailedAlert";
import { WorkspaceBuildLogsSection } from "./WorkspaceBuildLogsSection";
import {
	getActiveTransitionStats,
	WorkspaceBuildProgress,
} from "./WorkspaceBuildProgress";
import { WorkspaceDeletedBanner } from "./WorkspaceDeletedBanner";
import { WorkspaceTopbar } from "./WorkspaceTopbar";

type WorkspaceProps = {
	workspace: TypesGen.Workspace;
	template: TypesGen.Template;
	permissions: WorkspacePermissions;
	isUpdating: boolean;
	isRestarting: boolean;
	buildLogs?: TypesGen.ProvisionerJobLog[];
	latestVersion?: TypesGen.TemplateVersion;
	timings?: TypesGen.WorkspaceBuildTimings;
	sharingDisabled?: boolean;
	handleStart: (buildParameters?: TypesGen.WorkspaceBuildParameter[]) => void;
	handleStop: () => void;
	handleRestart: (buildParameters?: TypesGen.WorkspaceBuildParameter[]) => void;
	handleUpdate: () => void;
	handleCancel: () => void;
	handleDormantActivate: () => void;
	handleToggleFavorite: () => void;
	handleRetry: (buildParameters?: TypesGen.WorkspaceBuildParameter[]) => void;
	handleDebug: (buildParameters?: TypesGen.WorkspaceBuildParameter[]) => void;
};

/**
 * Workspace is the top-level component for viewing an individual workspace
 */
export const Workspace: React.FC<WorkspaceProps> = ({
	workspace,
	isUpdating,
	isRestarting,
	template,
	buildLogs,
	latestVersion,
	permissions,
	timings,
	handleStart,
	handleStop,
	handleRestart,
	handleUpdate,
	handleCancel,
	handleDormantActivate,
	handleToggleFavorite,
	handleRetry,
	handleDebug,
}) => {
	const getLink = useLinks();
	const createWorkspaceLink = `${getLink(
		linkToTemplate(workspace.organization_name, workspace.template_name),
	)}/workspace`;
	const templateName =
		workspace.template_display_name || workspace.template_name;

	const transitionStats =
		template !== undefined
			? getActiveTransitionStats(template, workspace)
			: undefined;

	const sidebarOption = useSearchParamsKey({ key: "sidebar" });
	const setSidebarOption = (newOption: string) => {
		if (sidebarOption.value === newOption) {
			sidebarOption.deleteValue();
		} else {
			sidebarOption.setValue(newOption);
		}
	};
	const sidebarId = useId();
	const sidebarToolbarRef = useRef<HTMLDivElement>(null);
	const sidebarPanelId = useId();
	const isSidebarPanelOpen =
		sidebarOption.value === "resources" || sidebarOption.value === "history";
	const openSidebarPanelId = isSidebarPanelOpen ? sidebarPanelId : undefined;

	const resources = [...workspace.latest_build.resources].sort(
		(a, b) => countAgents(b) - countAgents(a),
	);
	const visibleResources = resources.filter((r) => !r.hide);
	const resourcesNav = useResourcesNav(visibleResources);
	const selectedResource = resources.find(
		(r) => resourceOptionValue(r) === resourcesNav.value,
	);

	const workspaceRunning = workspace.latest_build.status === "running";
	const workspacePending = workspace.latest_build.status === "pending";
	const haveBuildLogs = (buildLogs ?? []).length > 0;
	const shouldShowBuildLogs = haveBuildLogs && !workspaceRunning;
	const provisionersHealthy =
		(workspace.latest_build.matched_provisioners?.available ?? 1) > 0;
	const shouldShowProvisionerAlert =
		workspacePending && !haveBuildLogs && !provisionersHealthy && !isRestarting;

	return (
		<div className="flex flex-col flex-1 min-h-0">
			<a
				href={`#${sidebarId}`}
				onClick={(e) => {
					e.preventDefault();
					// Focusing the toolbar moves focus to its current button.
					sidebarToolbarRef.current?.focus();
				}}
				className="sr-only focus-visible:not-sr-only focus-visible:absolute focus-visible:z-50 focus-visible:p-4 focus-visible:bg-surface-primary focus-visible:text-content-primary"
			>
				Skip to workspace sidebar
			</a>
			<WorkspaceTopbar
				workspace={workspace}
				template={template}
				permissions={permissions}
				latestVersion={latestVersion}
				isUpdating={isUpdating}
				isRestarting={isRestarting}
				handleStart={handleStart}
				handleStop={handleStop}
				handleRestart={handleRestart}
				handleUpdate={handleUpdate}
				handleCancel={handleCancel}
				handleRetry={handleRetry}
				handleDebug={handleDebug}
				handleDormantActivate={handleDormantActivate}
				handleToggleFavorite={handleToggleFavorite}
			/>

			<div className="flex flex-1 min-h-0">
				<section id={sidebarId} aria-label="Workspace sidebar" className="flex">
					<Toolbar.Root
						ref={sidebarToolbarRef}
						orientation="vertical"
						aria-label="Sidebar panels"
						className="flex flex-col h-full overflow-y-auto border-r border-r-border"
					>
						<Toolbar.Button asChild>
							<SidebarIconButton
								isActive={sidebarOption.value === "resources"}
								aria-controls={openSidebarPanelId}
								onClick={() => {
									setSidebarOption("resources");
								}}
							>
								<BlocksIcon className="size-icon-sm" />
								<span className="sr-only">Resources</span>
							</SidebarIconButton>
						</Toolbar.Button>
						<Toolbar.Button asChild>
							<SidebarIconButton
								isActive={sidebarOption.value === "history"}
								aria-controls={openSidebarPanelId}
								onClick={() => {
									setSidebarOption("history");
								}}
							>
								<HistoryIcon className="size-icon-sm" />
								<span className="sr-only">History</span>
							</SidebarIconButton>
						</Toolbar.Button>
					</Toolbar.Root>

					{isSidebarPanelOpen && (
						<div id={sidebarPanelId} className="flex">
							{sidebarOption.value === "resources" && (
								<ResourcesSidebar
									failed={workspace.latest_build.status === "failed"}
									resources={resources}
									isSelected={resourcesNav.isSelected}
									onChange={resourcesNav.select}
								/>
							)}
							{sidebarOption.value === "history" && (
								<HistorySidebar workspace={workspace} />
							)}
						</div>
					)}
				</section>

				<div className="relative w-full overflow-y-auto bg-[radial-gradient(circle_at_1px_1px,hsl(var(--content-disabled))_0,transparent_1px)] bg-position-[-2px_-2px] bg-size-[16px_16px] p-4 md:p-8">
					<div className="absolute top-0 left-0 right-0 h-32 bg-linear-to-b from-surface-primary to-transparent"></div>

					<div className="relative z-10">
						{selectedResource && (
							<ResourceMetadata
								resource={selectedResource}
								className="-mx-4 -mt-4 mb-6 md:-mx-8 md:-mt-8"
							/>
						)}
						<div className="flex flex-col gap-6 max-w-300 m-auto">
							{workspace.latest_build.status === "deleted" && (
								<WorkspaceDeletedBanner
									createWorkspaceLink={createWorkspaceLink}
									templateName={templateName}
								/>
							)}

							{shouldShowProvisionerAlert && (
								<ProvisionerStatusAlert
									matchingProvisioners={
										workspace.latest_build.matched_provisioners?.count
									}
									availableProvisioners={
										workspace.latest_build.matched_provisioners?.available ?? 0
									}
									tags={workspace.latest_build.job.tags}
								/>
							)}

							{workspace.latest_build.job.error && (
								<WorkspaceBuildFailedAlert build={workspace.latest_build} />
							)}

							{transitionStats !== undefined && (
								<WorkspaceBuildProgress
									workspace={workspace}
									transitionStats={transitionStats}
								/>
							)}

							{shouldShowBuildLogs && (
								<WorkspaceBuildLogsSection logs={buildLogs} />
							)}

							{selectedResource && (
								<section className="flex flex-col gap-6 grow min-w-0">
									{selectedResource.agents
										// If an agent has a `parent_id`, that means it is
										// child of another agent. We do not want these agents
										// to be displayed at the top-level on this page. We
										// want them to display _as children_ of their parents.
										?.filter((agent) => agent.parent_id === null)
										.map((agent) => (
											<AgentRow
												key={agent.id}
												agent={agent}
												subAgents={selectedResource.agents?.filter(
													(a) => a.parent_id === agent.id,
												)}
												workspace={workspace}
												template={template}
												onUpdateAgent={handleUpdate} // On updating the workspace the agent version is also updated
												onRestartWorkspace={
													permissions.updateWorkspace && workspaceRunning
														? () => handleRestart()
														: undefined
												}
											/>
										))}

									{(!selectedResource.agents ||
										selectedResource.agents?.length === 0) && (
										<div className="flex justify-center items-center size-full">
											<div>
												<h4 className="text-base font-medium">
													No agents are currently assigned to this resource.
												</h4>
											</div>
										</div>
									)}
								</section>
							)}

							<WorkspaceTimings
								provisionerTimings={timings?.provisioner_timings}
								agentScriptTimings={timings?.agent_script_timings}
								agentConnectionTimings={timings?.agent_connection_timings}
							/>
						</div>
					</div>
				</div>
			</div>
		</div>
	);
};

const countAgents = (resource: TypesGen.WorkspaceResource) => {
	return resource.agents ? resource.agents.length : 0;
};
