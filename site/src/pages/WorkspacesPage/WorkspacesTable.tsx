import { cn } from "cn";
import {
	BanIcon,
	CircleAlertIcon,
	EllipsisVerticalIcon,
	ExternalLinkIcon,
	FileIcon,
	PlayIcon,
	RefreshCcwIcon,
	RotateCcwIcon,
	SquareTerminalIcon,
	StarIcon,
} from "lucide-react";
import type React from "react";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { Link as RouterLink, useNavigate } from "react-router";
import { API } from "#/api/api";
import { templateVersion } from "#/api/queries/templates";
import {
	cancelBuild,
	deleteWorkspace,
	setOptimisticWorkspaceListBuildStatus,
	startWorkspace,
	stopWorkspace,
} from "#/api/queries/workspaces";
import type {
	DisplayApp,
	Template,
	Workspace,
	WorkspaceAgent,
	WorkspaceApp,
} from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { AvatarDataSkeleton } from "#/components/Avatar/AvatarDataSkeleton";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { ExternalImage } from "#/components/ExternalImage/ExternalImage";
import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	SelectableTable,
	SelectableTableCheckbox,
	SelectableTableRow,
	SelectableTableSelectAll,
} from "#/components/Table/SelectableTable";
import {
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
	TableRowLink,
} from "#/components/Table/Table";
import {
	TableLoaderSkeleton,
	TableRowSkeleton,
} from "#/components/TableLoader/TableLoader";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { useClickableTableRow } from "#/hooks/useClickableTableRow";
import {
	getTerminalHref,
	getVSCodeHref,
	isAppUrlValid,
	isExternalApp,
	openAppInNewWindow,
} from "#/modules/apps/apps";
import { useAppLink } from "#/modules/apps/useAppLink";
import { findWorkspaceAppWithAgent } from "#/modules/apps/workspaceApps";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import { abilitiesByWorkspaceStatus } from "#/modules/workspaces/actions";
import { WorkspaceBuildCancelDialog } from "#/modules/workspaces/WorkspaceBuildCancelDialog/WorkspaceBuildCancelDialog";
import { WorkspaceMoreActions } from "#/modules/workspaces/WorkspaceMoreActions/WorkspaceMoreActions";
import { WorkspaceOutdatedTooltip } from "#/modules/workspaces/WorkspaceOutdatedTooltip/WorkspaceOutdatedTooltip";
import { WorkspaceStatus } from "#/modules/workspaces/WorkspaceStatus/WorkspaceStatus";
import {
	useWorkspaceUpdate,
	WorkspaceUpdateDialogs,
} from "#/modules/workspaces/WorkspaceUpdateDialogs";
import { getDisplayWorkspaceTemplateName } from "#/utils/workspace";
import { WorkspaceSharingIndicator } from "./WorkspaceSharingIndicator";
import { WorkspacesEmpty } from "./WorkspacesEmpty";

type WorkspacesTableProps = {
	workspaces?: readonly Workspace[];
	checkedWorkspaces: readonly Workspace[];
	error?: unknown;
	isUsingFilter: boolean;
	onClearFilter: () => void;
	onCheckChange: (checkedWorkspaces: readonly Workspace[]) => void;
	templates?: Template[];
	canCreateTemplate: boolean;
	canCreateWorkspace: boolean;
	onActionSuccess: () => Promise<void>;
	onActionError: (error: unknown) => void;
	chatsByWorkspace?: Record<string, string>;
};

export const WorkspacesTable: React.FC<WorkspacesTableProps> = ({
	workspaces,
	checkedWorkspaces,
	isUsingFilter,
	onClearFilter,
	onCheckChange,
	templates,
	canCreateTemplate,
	canCreateWorkspace,
	onActionSuccess,
	onActionError,
	chatsByWorkspace,
}) => {
	const dashboard = useDashboard();
	const isLoading = !workspaces;
	const isEmpty = workspaces && workspaces.length === 0;
	const hideHeaders = isLoading || isEmpty;
	return (
		<SelectableTable
			aria-label="Workspaces"
			rows={(workspaces ?? []).map((workspace) => ({
				id: workspace.id,
				disabled: cantBeChecked(workspace),
			}))}
			selectedIds={new Set(checkedWorkspaces.map((workspace) => workspace.id))}
			onSelectionChange={(ids) => {
				onCheckChange(
					(workspaces ?? []).filter((workspace) => ids.has(workspace.id)),
				);
			}}
		>
			<TableHeader>
				<TableRow>
					{/* A td, not a th: the select-all control does not label the column. */}
					<TableCell className={cn("w-0", hideHeaders && "invisible")}>
						{!isLoading && (
							<Tooltip>
								<TooltipTrigger asChild>
									<div className="flex">
										<SelectableTableSelectAll
											aria-label="Select all workspaces"
											// The invisible ::after widens the hit area to 48px. It is
											// 40px tall so it stays inside the shorter header row and
											// does not overlap the first workspace row.
											className="my-0 after:absolute after:-inset-x-4 after:-inset-y-3 after:content-['']"
										/>
									</div>
								</TooltipTrigger>
								<TooltipContent>Select all workspaces</TooltipContent>
							</Tooltip>
						)}
					</TableCell>
					<TableHead className={cn("w-1/3", isEmpty && "invisible")}>
						{isLoading ? <Skeleton className="h-4 w-40" /> : "Name"}
					</TableHead>
					<TableHead className={cn("w-1/3", hideHeaders && "invisible")}>
						Template
					</TableHead>
					<TableHead className={cn("w-1/3", hideHeaders && "invisible")}>
						Status
					</TableHead>
					<TableHead className="w-0">
						<span className="sr-only">Actions</span>
					</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody className="[&_td]:h-18">
				{isLoading && <TableLoader />}
				{isEmpty && (
					<TableRow>
						<TableCell colSpan={999}>
							<WorkspacesEmpty
								templates={templates}
								isUsingFilter={isUsingFilter}
								onClearFilter={onClearFilter}
								canCreateTemplate={canCreateTemplate}
								canCreateWorkspace={canCreateWorkspace}
							/>
						</TableCell>
					</TableRow>
				)}
				{workspaces?.map((workspace) => {
					const activeOrg = dashboard.organizations.find(
						(o) => o.id === workspace.organization_id,
					);
					const workspacePageLink = `/@${workspace.owner_name}/${workspace.name}`;

					return (
						<WorkspacesRow
							workspace={workspace}
							workspacePageLink={workspacePageLink}
							key={workspace.id}
						>
							<TableCell>
								<div className="flex">
									<SelectableTableCheckbox
										data-testid={`checkbox-${workspace.id}`}
										aria-label={`Select workspace ${workspace.name}`}
										// The invisible ::after makes a 48x48 hit area without
										// changing the checkbox's size or the layout.
										className="after:absolute after:-inset-4 after:content-['']"
									/>
								</div>
							</TableCell>
							<TableHead scope="row">
								<AvatarData
									title={
										<div className="flex items-center gap-1">
											<WorkspaceName
												workspace={workspace}
												workspacePageLink={workspacePageLink}
											/>
											{workspace.favorite && (
												<StarIcon className="size-icon-xs" />
											)}
											{workspace.outdated && (
												<WorkspaceOutdatedTooltip workspace={workspace} />
											)}
											{chatsByWorkspace?.[workspace.id] && (
												<Badge size="sm" variant="info" hover asChild>
													<RouterLink
														to={`/agents/${chatsByWorkspace[workspace.id]}`}
														onClick={(e) => e.stopPropagation()}
														aria-label={`View agent conversation for ${workspace.name}`}
													>
														Agent
													</RouterLink>
												</Badge>
											)}
										</div>
									}
									subtitle={<WorkspaceOwnerSubtitle workspace={workspace} />}
									avatar={
										<Avatar
											src={workspace.owner_avatar_url}
											fallback={workspace.owner_name}
											size="lg"
										/>
									}
								/>
							</TableHead>

							<TableCell>
								<AvatarData
									title={
										<span className="truncate block max-w-52">
											{getDisplayWorkspaceTemplateName(workspace)}
										</span>
									}
									subtitle={
										dashboard.showOrganizations && (
											<>
												<span className="sr-only">Organization:</span>{" "}
												{activeOrg?.display_name || workspace.organization_name}
											</>
										)
									}
									avatar={
										<Avatar
											variant="icon"
											src={workspace.template_icon}
											fallback={getDisplayWorkspaceTemplateName(workspace)}
											size="lg"
										/>
									}
								/>
							</TableCell>

							<TableCell>
								<WorkspaceStatus workspace={workspace} />
							</TableCell>

							<WorkspaceRowActions
								workspace={workspace}
								onActionSuccess={onActionSuccess}
								onActionError={onActionError}
							/>
						</WorkspacesRow>
					);
				})}
			</TableBody>
		</SelectableTable>
	);
};

type WorkspacesRowProps = {
	workspace: Workspace;
	workspacePageLink: string;
	children?: React.ReactNode;
};

const WorkspacesRow: React.FC<WorkspacesRowProps> = ({
	workspace,
	workspacePageLink,
	children,
}) => {
	const navigate = useNavigate();

	const openLinkInNewTab = () => window.open(workspacePageLink, "_blank");
	// Mouse-only shortcut; keyboard and screen reader users open the workspace
	// from the name link.
	const { onClick, onAuxClick, className } = useClickableTableRow({
		onMiddleClick: openLinkInNewTab,
		onClick: (event) => {
			// Order of booleans actually matters here for Windows-Mac compatibility;
			// meta key is Cmd on Macs, but on Windows, it's either the Windows key,
			// or the key does nothing at all (depends on the browser)
			const shouldOpenInNewTab =
				event.shiftKey || event.metaKey || event.ctrlKey;

			if (shouldOpenInNewTab) {
				openLinkInNewTab();
			} else {
				navigate(workspacePageLink);
			}
		},
	});

	// The workspace page requires read access to the template.
	const clickable = workspace.template_loaded;

	return (
		<SelectableTableRow
			rowId={workspace.id}
			onClick={clickable ? onClick : undefined}
			onAuxClick={clickable ? onAuxClick : undefined}
			data-testid={`workspace-${workspace.id}`}
			className={clickable ? className : undefined}
		>
			{children}
		</SelectableTableRow>
	);
};

type WorkspaceNameProps = {
	workspace: Workspace;
	workspacePageLink: string;
};

const WorkspaceName: React.FC<WorkspaceNameProps> = ({
	workspace,
	workspacePageLink,
}) => {
	if (!workspace.template_loaded) {
		return (
			<>
				<span className="font-semibold whitespace-nowrap">
					{workspace.name}
				</span>
				<InfoTooltip
					type="warning"
					size="small"
					ariaLabel="Template unavailable"
				>
					This workspace's template was deleted or you don't have permission to
					view it, so you can't open or manage it.
				</InfoTooltip>
			</>
		);
	}

	return (
		<TableRowLink
			to={workspacePageLink}
			className="font-semibold whitespace-nowrap select-none"
		>
			{workspace.name}
		</TableRowLink>
	);
};

type WorkspaceOwnerSubtitleProps = {
	workspace: Workspace;
};

const WorkspaceOwnerSubtitle: React.FC<WorkspaceOwnerSubtitleProps> = ({
	workspace,
}) => {
	return (
		<div className="flex items-center gap-1">
			<span className="sr-only">Owner: </span>
			<div className="flex gap-2">
				{workspace.owner_name}
				{workspace.shared_with && workspace.shared_with.length > 0 && (
					<WorkspaceSharingIndicator
						sharedWith={workspace.shared_with}
						// The sharing settings page requires read access to the template.
						settingsPath={
							workspace.template_loaded
								? `/@${workspace.owner_name}/${workspace.name}/settings/sharing`
								: undefined
						}
					/>
				)}
			</div>
		</div>
	);
};

const TableLoader: React.FC = () => {
	return (
		<TableLoaderSkeleton>
			<TableRowSkeleton>
				<TableCell>
					<div className="flex">
						<Checkbox disabled />
					</div>
				</TableCell>
				<TableCell className="w-2/6">
					<AvatarDataSkeleton />
				</TableCell>
				<TableCell className="w-2/6">
					<AvatarDataSkeleton />
				</TableCell>
				<TableCell className="w-2/6">
					<Skeleton className="h-4 w-1/2" />
				</TableCell>
				<TableCell className="w-0 ">
					<div className="flex gap-1 justify-end">
						<Skeleton className="size-10" />
						<Button size="icon-lg" variant="subtle" disabled>
							<EllipsisVerticalIcon aria-hidden="true" />
						</Button>
					</div>
				</TableCell>
			</TableRowSkeleton>
		</TableLoaderSkeleton>
	);
};

const cantBeChecked = (workspace: Workspace) => {
	return (
		!workspace.template_loaded ||
		["deleting", "pending"].includes(workspace.latest_build.status)
	);
};

// Without the template, no action or app link works: builds read the template
// as the requester, the terminal and IDE links can't load the workspace, and
// whether other apps open depends on each app.
const WorkspaceRowActions: React.FC<WorkspaceActionsCellProps> = (props) => {
	if (!props.workspace.template_loaded) {
		return <TableCell />;
	}
	return <WorkspaceActionsCell {...props} />;
};

type WorkspaceActionsCellProps = {
	workspace: Workspace;
	onActionSuccess: () => Promise<void>;
	onActionError: (error: unknown) => void;
};

const WorkspaceActionsCell: React.FC<WorkspaceActionsCellProps> = ({
	workspace,
	onActionSuccess,
	onActionError,
}) => {
	const { user } = useAuthenticated();

	const queryClient = useQueryClient();
	const abilities = abilitiesByWorkspaceStatus(workspace, {
		canDebug: false,
		isOwner: user.roles.find((role) => role.name === "owner") !== undefined,
	});

	const startWorkspaceOptions = startWorkspace(workspace, queryClient);
	const startWorkspaceMutation = useMutation({
		...startWorkspaceOptions,
		onSuccess: async (build) => {
			startWorkspaceOptions.onSuccess(build);
			await onActionSuccess();
		},
		onError: onActionError,
	});

	const stopWorkspaceOptions = stopWorkspace(workspace, queryClient);
	const stopWorkspaceMutation = useMutation({
		...stopWorkspaceOptions,
		onSuccess: async (build) => {
			stopWorkspaceOptions.onSuccess(build);
			await onActionSuccess();
		},
		onError: onActionError,
	});

	const restartWorkspaceMutation = useMutation({
		mutationFn: API.restartWorkspace,
		// restartWorkspace resolves only after the full stop/start sequence and
		// the list has no live updates, so optimistically show the row as
		// stopping. This reflects the restart immediately and flips the list to
		// its fast poll interval, which then tracks the real build statuses.
		onMutate: async () => {
			await queryClient.cancelQueries({
				queryKey: ["workspaces"],
			});
			return {
				rollback: setOptimisticWorkspaceListBuildStatus(
					queryClient,
					workspace.id,
					"stopping",
					"stop",
				),
			};
		},
		onSuccess: async () => {
			await onActionSuccess();
		},
		onError: (error, _variables, context) => {
			context?.rollback?.();
			onActionError(error);
		},
	});

	const cancelJobOptions = cancelBuild(workspace, queryClient);
	const cancelBuildMutation = useMutation({
		...cancelJobOptions,
		onSuccess: async () => {
			cancelJobOptions.onSuccess();
			await onActionSuccess();
		},
		onError: onActionError,
	});

	const { data: latestVersion } = useQuery({
		...templateVersion(workspace.template_active_version_id),
		enabled: workspace.outdated,
	});
	const workspaceUpdate = useWorkspaceUpdate({
		workspace,
		latestVersion,
		onSuccess: onActionSuccess,
		onError: onActionError,
	});

	const deleteWorkspaceOptions = deleteWorkspace(workspace, queryClient);
	const deleteWorkspaceMutation = useMutation({
		...deleteWorkspaceOptions,
		onSuccess: async (build) => {
			deleteWorkspaceOptions.onSuccess(build);
			await onActionSuccess();
		},
		onError: onActionError,
	});

	const [isStopConfirmOpen, setIsStopConfirmOpen] = useState(false);
	const [isRestartConfirmOpen, setIsRestartConfirmOpen] = useState(false);
	const [isCancelConfirmOpen, setIsCancelConfirmOpen] = useState(false);
	const [confirmReturnFocus, setConfirmReturnFocus] =
		useState<ReturnFocusTargets>();
	const returnFocusFromConfirm = (event: Event) => {
		event.preventDefault();
		focusOpenerOrRowLink(confirmReturnFocus);
	};
	const openUpdateDialog = (event: React.MouseEvent<HTMLButtonElement>) => {
		setConfirmReturnFocus(resolveReturnFocusTargets(event.currentTarget));
		workspaceUpdate.update();
	};

	const isRetrying =
		startWorkspaceMutation.isPending ||
		stopWorkspaceMutation.isPending ||
		deleteWorkspaceMutation.isPending;

	const retry = () => {
		switch (workspace.latest_build.transition) {
			case "start":
				startWorkspaceMutation.mutate({});
				break;
			case "stop":
				stopWorkspaceMutation.mutate({});
				break;
			case "delete":
				deleteWorkspaceMutation.mutate({});
				break;
		}
	};

	return (
		<TableCell
			onClick={(e) => {
				// Prevent the click in the actions to trigger the row click
				e.stopPropagation();
			}}
		>
			<div className="flex gap-1 justify-end">
				{workspace.latest_build.status === "running" &&
					(workspace.latest_app_status ? (
						<WorkspaceAppStatusLinks workspace={workspace} />
					) : (
						<WorkspaceApps workspace={workspace} />
					))}

				{abilities.actions.includes("start") && (
					<PrimaryAction
						onClick={() => startWorkspaceMutation.mutate({})}
						isLoading={startWorkspaceMutation.isPending}
						label="Start workspace"
					>
						<PlayIcon />
					</PrimaryAction>
				)}

				{abilities.actions.includes("updateAndStart") && (
					<PrimaryAction
						onClick={openUpdateDialog}
						isLoading={workspaceUpdate.isUpdating}
						label="Update and start workspace"
					>
						<RotateCcwIcon />
					</PrimaryAction>
				)}

				{abilities.actions.includes("updateAndStartRequireActiveVersion") && (
					<PrimaryAction
						onClick={openUpdateDialog}
						isLoading={workspaceUpdate.isUpdating}
						label="This template requires automatic updates on workspace startup. Contact your administrator if you want to preserve the template version."
					>
						<PlayIcon />
					</PrimaryAction>
				)}

				{abilities.actions.includes("updateAndRestart") && (
					<PrimaryAction
						onClick={openUpdateDialog}
						isLoading={workspaceUpdate.isUpdating}
						label="Update and restart workspace"
					>
						<RotateCcwIcon />
					</PrimaryAction>
				)}

				{abilities.actions.includes("updateAndRestartRequireActiveVersion") && (
					<PrimaryAction
						onClick={openUpdateDialog}
						isLoading={workspaceUpdate.isUpdating}
						label="This template requires automatic updates on workspace restart. Contact your administrator if you want to preserve the template version."
					>
						<PlayIcon />
					</PrimaryAction>
				)}

				{abilities.canCancel && (
					<PrimaryAction
						onClick={(event) => {
							setConfirmReturnFocus(
								resolveReturnFocusTargets(event.currentTarget),
							);
							setIsCancelConfirmOpen(true);
						}}
						isLoading={cancelBuildMutation.isPending}
						label="Cancel build"
					>
						<BanIcon />
					</PrimaryAction>
				)}

				{abilities.actions.includes("retry") && (
					<PrimaryAction
						onClick={retry}
						isLoading={isRetrying}
						label="Retry build"
					>
						<RefreshCcwIcon />
					</PrimaryAction>
				)}

				<WorkspaceMoreActions
					workspace={workspace}
					canAcceptJobs={abilities.canAcceptJobs}
					onStop={
						abilities.actions.includes("stop")
							? (returnFocusElement) => {
									setConfirmReturnFocus(
										resolveReturnFocusTargets(returnFocusElement),
									);
									setIsStopConfirmOpen(true);
								}
							: undefined
					}
					isStopping={stopWorkspaceMutation.isPending}
					onRestart={
						abilities.actions.includes("restart")
							? (returnFocusElement) => {
									setConfirmReturnFocus(
										resolveReturnFocusTargets(returnFocusElement),
									);
									setIsRestartConfirmOpen(true);
								}
							: undefined
					}
					isRestarting={restartWorkspaceMutation.isPending}
					onActionSuccess={onActionSuccess}
				/>
			</div>
			{/* Stop workspace confirmation dialog */}
			<ConfirmDialog
				open={isStopConfirmOpen}
				title="Stop workspace"
				description={`Are you sure you want to stop the workspace "${workspace.name}"? This will terminate all running processes and disconnect any active sessions.`}
				confirmText="Stop"
				onClose={() => setIsStopConfirmOpen(false)}
				onCloseAutoFocus={returnFocusFromConfirm}
				onConfirm={() => {
					stopWorkspaceMutation.mutate({});
					setIsStopConfirmOpen(false);
				}}
				type="delete"
			/>

			{/* Restart workspace confirmation dialog */}
			<ConfirmDialog
				open={isRestartConfirmOpen}
				title="Restart workspace"
				description={`Are you sure you want to restart the workspace "${workspace.name}"? This will stop all running processes and delete non-persistent data.`}
				confirmText="Restart"
				onClose={() => setIsRestartConfirmOpen(false)}
				onCloseAutoFocus={returnFocusFromConfirm}
				onConfirm={() => {
					restartWorkspaceMutation.mutate({ workspace });
					setIsRestartConfirmOpen(false);
				}}
				type="info"
			/>

			<WorkspaceUpdateDialogs
				{...workspaceUpdate.dialogProps}
				onCloseAutoFocus={returnFocusFromConfirm}
			/>

			<WorkspaceBuildCancelDialog
				open={isCancelConfirmOpen}
				onClose={() => setIsCancelConfirmOpen(false)}
				onCloseAutoFocus={returnFocusFromConfirm}
				onConfirm={() => {
					cancelBuildMutation.mutate();
					setIsCancelConfirmOpen(false);
				}}
				workspace={workspace}
			/>
		</TableCell>
	);
};

type ReturnFocusTargets = {
	opener: HTMLElement | null;
	rowLink: HTMLElement | null;
};

// Resolved when the dialog opens, while the opener is still in its row.
const resolveReturnFocusTargets = (
	opener: HTMLElement | null,
): ReturnFocusTargets => ({
	opener,
	rowLink: opener?.closest("tr")?.querySelector("th a") ?? null,
});

// A confirmed action disables or removes the control that opened the dialog,
// and focusing it then does nothing, so fall back to the row's workspace name
// link.
const focusOpenerOrRowLink = (targets: ReturnFocusTargets | undefined) => {
	targets?.opener?.focus();
	if (document.activeElement !== targets?.opener) {
		targets?.rowLink?.focus();
	}
};

type PrimaryActionProps = React.PropsWithChildren<{
	label: string;
	isLoading?: boolean;
	onClick: (event: React.MouseEvent<HTMLButtonElement>) => void;
}>;

const PrimaryAction: React.FC<PrimaryActionProps> = ({
	onClick,
	isLoading,
	label,
	children,
}) => {
	return (
		<Tooltip>
			<TooltipTrigger asChild>
				<Button
					variant="outline"
					size="icon-lg"
					onClick={onClick}
					disabled={isLoading}
				>
					<Spinner loading={isLoading}>{children}</Spinner>
					<span className="sr-only">{label}</span>
				</Button>
			</TooltipTrigger>
			<TooltipContent>{label}</TooltipContent>
		</Tooltip>
	);
};

// The total number of apps that can be displayed in the workspace row
const WORKSPACE_APPS_SLOTS = 4;

// Helpers have no shortcut. Excluding them, rather than listing the shortcut
// types, makes a new display app fail to compile until it gets a name and a
// display order.
type BuiltinShortcutType = Exclude<
	DisplayApp,
	"port_forwarding_helper" | "ssh_helper"
>;

const BUILTIN_SHORTCUT_NAMES: Record<BuiltinShortcutType, string> = {
	vscode: "VSCode",
	vscode_insiders: "VSCode Insiders",
	web_terminal: "terminal",
};

const SHORTCUT_DISPLAY_ORDER: Record<WorkspaceShortcut["type"], number> = {
	vscode: 0,
	vscode_insiders: 1,
	app: 2,
	web_terminal: 3,
};

type WorkspaceShortcut = { agent: WorkspaceAgent; name: string } & (
	| { type: BuiltinShortcutType }
	| { type: "app"; app: WorkspaceApp }
);

/**
 * Sub-agents such as devcontainers contribute too, and the API's agent and app
 * order decides which shortcuts claim the slots. A name that several shortcuts
 * share is suffixed with its agent's name.
 */
const getWorkspaceShortcuts = (workspace: Workspace): WorkspaceShortcut[] => {
	const agents = workspace.latest_build.resources
		.filter((r) => !r.hide)
		.flatMap((r) => r.agents ?? []);

	const builtins = agents
		.flatMap((agent) =>
			agent.display_apps
				.filter(
					(type): type is BuiltinShortcutType =>
						type !== "port_forwarding_helper" && type !== "ssh_helper",
				)
				.map(
					(type): WorkspaceShortcut => ({
						type,
						agent,
						name: BUILTIN_SHORTCUT_NAMES[type],
					}),
				),
		)
		.slice(0, WORKSPACE_APPS_SLOTS);

	const apps = agents
		.flatMap((agent) =>
			agent.apps
				.filter(
					(app) =>
						(app.health === "healthy" || app.health === "disabled") &&
						!app.hidden,
				)
				.map(
					(app): WorkspaceShortcut => ({
						type: "app",
						app,
						agent,
						name: app.display_name ?? app.slug,
					}),
				),
		)
		.slice(0, WORKSPACE_APPS_SLOTS - builtins.length);

	const shortcuts = [...builtins, ...apps].sort(
		(a, b) => SHORTCUT_DISPLAY_ORDER[a.type] - SHORTCUT_DISPLAY_ORDER[b.type],
	);

	const nameCounts = new Map<string, number>();
	for (const { name } of shortcuts) {
		nameCounts.set(name, (nameCounts.get(name) ?? 0) + 1);
	}
	return shortcuts.map((shortcut) =>
		(nameCounts.get(shortcut.name) ?? 0) > 1
			? { ...shortcut, name: `${shortcut.name} (${shortcut.agent.name})` }
			: shortcut,
	);
};

type WorkspaceAppsProps = {
	workspace: Workspace;
};

const WorkspaceApps: React.FC<WorkspaceAppsProps> = ({ workspace }) => {
	return getWorkspaceShortcuts(workspace).map((shortcut) => {
		const { agent, name } = shortcut;
		switch (shortcut.type) {
			case "vscode":
			case "vscode_insiders":
				return (
					<VSCodeIconLink
						key={`${shortcut.type}-${agent.id}`}
						variant={shortcut.type === "vscode" ? "vscode" : "vscode-insiders"}
						label={`Open ${name}`}
						owner={workspace.owner_name}
						workspace={workspace.name}
						agent={agent.name}
						folder={agent.expanded_directory}
					/>
				);
			case "app":
				return (
					<IconAppLink
						key={shortcut.app.id}
						app={shortcut.app}
						name={name}
						workspace={workspace}
						agent={agent}
					/>
				);
			case "web_terminal": {
				const href = getTerminalHref({
					username: workspace.owner_name,
					workspace: workspace.name,
					agent: agent.name,
				});
				return (
					<BaseIconLink
						key={`terminal-${agent.id}`}
						href={href}
						onClick={(e) => {
							e.preventDefault();
							openAppInNewWindow(href);
						}}
						label={`Open ${name}`}
					>
						<SquareTerminalIcon className="size-7!" />
					</BaseIconLink>
				);
			}
		}
	});
};

type WorkspaceAppStatusLinksProps = {
	workspace: Workspace;
};

const WorkspaceAppStatusLinks: React.FC<WorkspaceAppStatusLinksProps> = ({
	workspace,
}) => {
	const status = workspace.latest_app_status;
	const appWithAgent = status
		? findWorkspaceAppWithAgent(workspace, status.agent_id, status.app_id)
		: undefined;

	return (
		<>
			{appWithAgent && (
				<IconAppLink
					app={appWithAgent}
					workspace={workspace}
					agent={appWithAgent.agent}
				/>
			)}

			{status?.uri && status?.uri !== "n/a" && (
				<BaseIconLink label={status.uri} href={status.uri} target="_blank">
					{status.uri.startsWith("file://") ? (
						<FileIcon />
					) : (
						<ExternalLinkIcon />
					)}
				</BaseIconLink>
			)}
		</>
	);
};

type IconAppLinkProps = {
	app: WorkspaceApp;
	/** Overrides the app's display name, for example to make it unique. */
	name?: string;
	workspace: Workspace;
	agent: WorkspaceAgent;
};

const IconAppLink: React.FC<IconAppLinkProps> = ({
	app,
	name: nameOverride,
	workspace,
	agent,
}) => {
	const link = useAppLink(app, {
		workspace,
		agent,
	});
	const name = nameOverride ?? link.label;

	// Render a non-navigating icon with an explanatory tooltip instead of a
	// broken link.
	const hasInvalidUrl = !isAppUrlValid(app);
	if (hasInvalidUrl || link.isBlocked) {
		return (
			<BaseIconLink
				key={app.id}
				label={
					hasInvalidUrl
						? `${name} has an invalid URL`
						: `${name} has an untrusted URL`
				}
				onClick={() => {}}
			>
				{app.icon ? (
					<ExternalImage src={app.icon} />
				) : (
					<CircleAlertIcon
						aria-hidden="true"
						className="size-icon-sm text-border-warning"
					/>
				)}
			</BaseIconLink>
		);
	}

	// Preserve the browser's normal handoff to custom protocol handlers.
	const openInNewTab =
		app.open_in === "tab" && (!isExternalApp(app) || /^https?:/i.test(app.url));

	return (
		<BaseIconLink
			key={app.id}
			label={`Open ${name}`}
			href={link.href}
			onClick={link.onClick}
			target={openInNewTab ? "_blank" : undefined}
			rel={openInNewTab ? "noreferrer" : undefined}
		>
			<ExternalImage src={app.icon ?? "/icon/widgets.svg"} />
		</BaseIconLink>
	);
};

type VSCodeIconLinkProps = {
	variant: "vscode" | "vscode-insiders";
	label: string;
	owner: string;
	workspace: string;
	agent: string;
	folder?: string;
};

// Generates an API key on click instead of on page load, since
// key generation is a POST request that should only fire when
// the user actually wants to open VS Code.
const VSCodeIconLink: React.FC<VSCodeIconLinkProps> = ({
	variant,
	label,
	owner,
	workspace,
	agent,
	folder,
}) => {
	const generateKeyMutation = useMutation({
		mutationFn: () => API.getApiKey(),
		onSuccess: ({ key }) => {
			// We use a `location.href` here instead of a `navigate` because
			// these are protocol-specific links.
			location.href = getVSCodeHref(variant, {
				owner,
				workspace,
				token: key,
				agent,
				folder,
			});
		},
	});

	return (
		<BaseIconLink
			label={label}
			isLoading={generateKeyMutation.isPending}
			onClick={() => {
				if (!generateKeyMutation.isPending) {
					generateKeyMutation.mutate();
				}
			}}
		>
			<ExternalImage
				src={
					variant === "vscode" ? "/icon/code.svg" : "/icon/code-insiders.svg"
				}
				alt=""
			/>
		</BaseIconLink>
	);
};

type BaseIconLinkCommonProps = React.PropsWithChildren<{
	label: string;
	isLoading?: boolean;
}>;

type BaseIconLinkAnchorProps = BaseIconLinkCommonProps & {
	href: string;
	onClick?: (e: React.MouseEvent<HTMLAnchorElement>) => void;
	target?: string;
	rel?: string;
};

type BaseIconLinkButtonProps = BaseIconLinkCommonProps & {
	href?: never;
	onClick: (e: React.MouseEvent<HTMLButtonElement>) => void;
};

type BaseIconLinkProps = BaseIconLinkAnchorProps | BaseIconLinkButtonProps;

const BaseIconLink: React.FC<BaseIconLinkProps> = ({
	isLoading,
	label,
	children,
	...rest
}) => {
	const loadingClass = isLoading ? "animate-pulse" : "";

	return (
		<Tooltip>
			<TooltipTrigger asChild>
				{rest.href !== undefined ? (
					<Button variant="outline" size="icon-lg" asChild disabled={isLoading}>
						<a
							target={rest.target}
							rel={rest.rel}
							className={loadingClass}
							href={rest.href}
							onClick={(e) => {
								e.stopPropagation();
								rest.onClick?.(e);
							}}
						>
							{children}
							<span className="sr-only">{label}</span>
						</a>
					</Button>
				) : (
					<Button
						variant="outline"
						size="icon-lg"
						className={loadingClass}
						onClick={(e) => {
							e.stopPropagation();
							rest.onClick(e);
						}}
						disabled={isLoading}
					>
						{children}
						<span className="sr-only">{label}</span>
					</Button>
				)}
			</TooltipTrigger>
			<TooltipContent>{label}</TooltipContent>
		</Tooltip>
	);
};
