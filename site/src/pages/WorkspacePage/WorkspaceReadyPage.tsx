import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { API } from "#/api/api";
import {
	type ApiError,
	getErrorDetail,
	getErrorMessage,
	isApiError,
} from "#/api/errors";
import { templateVersion } from "#/api/queries/templates";
import { workspaceBuildTimings } from "#/api/queries/workspaceBuilds";
import {
	activate,
	cancelBuild,
	deleteWorkspace,
	startWorkspace,
	stopWorkspace,
	toggleFavorite,
} from "#/api/queries/workspaces";
import type * as TypesGen from "#/api/typesGenerated";
import {
	ConfirmDialog,
	type ConfirmDialogProps,
} from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { toast } from "#/components/Toaster/toast";
import { useMediaQuery } from "#/hooks/useMediaQuery";
import { useWorkspaceBuildLogs } from "#/hooks/useWorkspaceBuildLogs";
import { EphemeralParametersDialog } from "#/modules/workspaces/EphemeralParametersDialog/EphemeralParametersDialog";
import { WorkspaceErrorDialog } from "#/modules/workspaces/ErrorDialog/WorkspaceErrorDialog";
import type { WorkspacePermissions } from "#/modules/workspaces/permissions";
import { WorkspaceBuildCancelDialog } from "#/modules/workspaces/WorkspaceBuildCancelDialog/WorkspaceBuildCancelDialog";
import {
	useWorkspaceUpdate,
	WorkspaceUpdateDialogs,
} from "#/modules/workspaces/WorkspaceUpdateDialogs";
import { pageTitle } from "#/utils/page";
import { Workspace } from "./Workspace";

type WorkspaceReadyPageProps = {
	template: TypesGen.Template;
	workspace: TypesGen.Workspace;
	permissions: WorkspacePermissions;
};

export const WorkspaceReadyPage: React.FC<WorkspaceReadyPageProps> = ({
	workspace,
	template,
	permissions,
}) => {
	const queryClient = useQueryClient();

	// Build logs
	const shouldStreamBuildLogs = workspace.latest_build.status !== "running";
	const buildLogs = useWorkspaceBuildLogs(
		workspace.latest_build.id,
		shouldStreamBuildLogs,
	);

	// Restart
	const [confirmingRestart, setConfirmingRestart] = useState<{
		open: boolean;
		buildParameters?: TypesGen.WorkspaceBuildParameter[];
	}>({ open: false });

	const [workspaceErrorDialog, setWorkspaceErrorDialog] = useState<{
		open: boolean;
		error?: ApiError;
	}>({ open: false });

	const handleError = (error: unknown) => {
		if (isApiError(error) && error.code === "ERR_BAD_REQUEST") {
			setWorkspaceErrorDialog({
				open: true,
				error: error,
			});
		} else {
			toast.error(
				getErrorMessage(
					error,
					`Failed to build workspace "${workspace.name}".`,
				),
				{
					description: getErrorDetail(error),
				},
			);
		}
	};

	const [ephemeralParametersDialog, setEphemeralParametersDialog] = useState<{
		open: boolean;
		action: "start" | "restart";
		buildParameters?: TypesGen.WorkspaceBuildParameter[];
		ephemeralParameters: TypesGen.TemplateVersionParameter[];
	}>({ open: false, action: "start", ephemeralParameters: [] });

	// Users who must stay on the active version can only fix parameters
	// against the active version, so send them there from the error dialog.
	const parametersVersionId =
		workspace.outdated &&
		workspace.template_require_active_version &&
		!permissions.updateWorkspaceVersion
			? workspace.template_active_version_id
			: workspace.latest_build.template_version_id;

	const [isCancelConfirmOpen, setIsCancelConfirmOpen] = useState(false);

	const { mutate: mutateRestartWorkspace, isPending: isRestarting } =
		useMutation({
			mutationFn: API.restartWorkspace,
			onError: (error: unknown) => {
				handleError(error);
			},
		});

	// Favicon
	const favicon = getFaviconByStatus(workspace.latest_build);
	const prefersDark = useMediaQuery("(prefers-color-scheme: dark)");
	// We want the favicon the opposite of the theme.
	const faviconTheme = prefersDark ? "light" : "dark";

	// Active version
	const { data: latestVersion } = useQuery({
		...templateVersion(workspace.template_active_version_id),
		enabled: workspace.outdated,
	});

	// Update workspace
	const workspaceUpdate = useWorkspaceUpdate({
		workspace,
		latestVersion,
	});

	// Delete workspace
	const deleteWorkspaceMutation = useMutation({
		...deleteWorkspace(workspace, queryClient),
		onError: (error: unknown) => {
			handleError(error);
		},
	});

	// Activate workspace
	const activateWorkspaceMutation = useMutation({
		...activate(workspace, queryClient),
		onError: (error: unknown) => {
			handleError(error);
		},
	});

	// Stop workspace
	const stopWorkspaceMutation = useMutation({
		...stopWorkspace(workspace, queryClient),
		onError: (error: unknown) => {
			handleError(error);
		},
	});

	// Start workspace
	const startWorkspaceMutation = useMutation({
		...startWorkspace(workspace, queryClient),
		onError: (error: unknown) => {
			handleError(error);
		},
	});

	// Retry workspace (stop-before-start for failed workspaces)
	const retryWorkspaceMutation = useMutation({
		...startWorkspace(workspace, queryClient),
		mutationFn: ({
			buildParameters,
			logLevel,
		}: {
			buildParameters?: TypesGen.WorkspaceBuildParameter[];
			logLevel?: TypesGen.ProvisionerLogLevel;
		}) => {
			return API.retryWorkspace(
				workspace,
				workspace.latest_build.template_version_id,
				logLevel,
				buildParameters,
			);
		},
		onError: (error: unknown) => {
			handleError(error);
		},
	});

	// Toggle workspace favorite
	const toggleFavoriteMutation = useMutation({
		...toggleFavorite(workspace, queryClient),
		onError: (error: unknown) => {
			handleError(error);
		},
	});

	// Cancel build
	const cancelBuildMutation = useMutation({
		...cancelBuild(workspace, queryClient),
		onError: (error: unknown) => {
			handleError(error);
		},
	});

	// Workspace Timings.
	const timingsQuery = useQuery(workspaceBuildTimings(workspace.latest_build));

	const checkEphemeralParameters = async (
		buildParameters?: TypesGen.WorkspaceBuildParameter[],
	) => {
		try {
			const dynamicParameters = await API.getDynamicParameters(
				workspace.latest_build.template_version_id,
				workspace.owner_id,
				buildParameters || [],
			);

			const ephemeralParameters = dynamicParameters.filter(
				(param) => param.ephemeral,
			);

			return {
				hasEphemeral: ephemeralParameters.length > 0,
				ephemeralParameters,
			};
		} catch (_error) {
			return { hasEphemeral: false, ephemeralParameters: [] };
		}
	};

	const runLastBuild = async (
		buildParameters: TypesGen.WorkspaceBuildParameter[] | undefined,
		debug: boolean,
	) => {
		const logLevel = debug ? "debug" : undefined;

		const { hasEphemeral, ephemeralParameters } =
			await checkEphemeralParameters(buildParameters);
		if (hasEphemeral) {
			setEphemeralParametersDialog({
				open: true,
				action: "start",
				buildParameters,
				ephemeralParameters,
			});
		} else {
			switch (workspace.latest_build.transition) {
				case "start":
					retryWorkspaceMutation.mutate({
						logLevel,
						buildParameters,
					});
					break;
				case "stop":
					stopWorkspaceMutation.mutate({ logLevel });
					break;
				case "delete":
					deleteWorkspaceMutation.mutate({ log_level: logLevel });
					break;
			}
		}
	};

	const handleRetry = async (
		buildParameters?: TypesGen.WorkspaceBuildParameter[],
	) => {
		await runLastBuild(buildParameters, false);
	};

	const handleDebug = async (
		buildParameters?: TypesGen.WorkspaceBuildParameter[],
	) => {
		await runLastBuild(buildParameters, true);
	};

	return (
		<>
			<title>{pageTitle(`${workspace.owner_name}/${workspace.name}`)}</title>
			<link
				rel="alternate icon"
				type="image/png"
				href={`/favicons/${favicon}-${faviconTheme}.png`}
			/>
			<link
				rel="icon"
				type="image/svg+xml"
				href={`/favicons/${favicon}-${faviconTheme}.svg`}
			/>

			<Workspace
				permissions={permissions}
				isUpdating={workspaceUpdate.isUpdating}
				isRestarting={isRestarting}
				workspace={workspace}
				latestVersion={latestVersion}
				template={template}
				buildLogs={buildLogs}
				timings={timingsQuery.data}
				handleStart={async (buildParameters) => {
					const { hasEphemeral, ephemeralParameters } =
						await checkEphemeralParameters(buildParameters);
					if (hasEphemeral) {
						setEphemeralParametersDialog({
							open: true,
							action: "start",
							buildParameters,
							ephemeralParameters,
						});
					} else {
						startWorkspaceMutation.mutate({ buildParameters });
					}
				}}
				handleStop={() => {
					stopWorkspaceMutation.mutate({});
				}}
				handleRestart={async (buildParameters) => {
					const { hasEphemeral, ephemeralParameters } =
						await checkEphemeralParameters(buildParameters);
					if (hasEphemeral) {
						setEphemeralParametersDialog({
							open: true,
							action: "restart",
							buildParameters,
							ephemeralParameters,
						});
					} else {
						setConfirmingRestart({ open: true, buildParameters });
					}
				}}
				handleUpdate={workspaceUpdate.update}
				handleCancel={() => setIsCancelConfirmOpen(true)}
				handleRetry={handleRetry}
				handleDebug={handleDebug}
				handleDormantActivate={async () => {
					try {
						await activateWorkspaceMutation.mutateAsync();
					} catch (e) {
						toast.error(
							getErrorMessage(
								e,
								`Error activating workspace "${workspace.name}".`,
							),
							{
								description: getErrorDetail(e),
							},
						);
					}
				}}
				handleToggleFavorite={() => {
					toggleFavoriteMutation.mutate();
				}}
			/>

			<WarningDialog
				open={confirmingRestart.open}
				onConfirm={() => {
					mutateRestartWorkspace({
						workspace,
						buildParameters: confirmingRestart.buildParameters,
					});
					setConfirmingRestart({ open: false });
				}}
				onClose={() => setConfirmingRestart({ open: false })}
				title="Restart your workspace?"
				confirmText="Restart"
				description={
					<>
						Restarting your workspace will stop all running processes and{" "}
						<strong>delete non-persistent data</strong>.
					</>
				}
			/>

			<WorkspacePageCancelDialog
				open={isCancelConfirmOpen}
				onClose={() => setIsCancelConfirmOpen(false)}
				onConfirm={() => {
					cancelBuildMutation.mutate();
					setIsCancelConfirmOpen(false);
				}}
				workspace={workspace}
			/>

			<WorkspacePageEphemeralParametersDialog
				open={ephemeralParametersDialog.open}
				onClose={() =>
					setEphemeralParametersDialog({
						...ephemeralParametersDialog,
						open: false,
					})
				}
				onContinue={() => {
					if (ephemeralParametersDialog.action === "start") {
						startWorkspaceMutation.mutate({
							buildParameters: ephemeralParametersDialog.buildParameters,
						});
					} else {
						setConfirmingRestart({
							open: true,
							buildParameters: ephemeralParametersDialog.buildParameters,
						});
					}
					setEphemeralParametersDialog({
						...ephemeralParametersDialog,
						open: false,
					});
				}}
				ephemeralParameters={ephemeralParametersDialog.ephemeralParameters}
				workspaceOwner={workspace.owner_name}
				workspaceName={workspace.name}
				templateVersionId={workspace.latest_build.template_version_id}
			/>

			<WorkspacePageUpdateDialogs {...workspaceUpdate.dialogProps} />

			<WorkspaceErrorDialog
				open={workspaceErrorDialog.open}
				error={workspaceErrorDialog.error}
				onClose={() => setWorkspaceErrorDialog({ open: false })}
				workspaceOwner={workspace.owner_name}
				workspaceName={workspace.name}
				templateVersionId={parametersVersionId}
				isDeleting={false}
			/>
		</>
	);
};

const WarningDialog: React.FC<
	Pick<
		ConfirmDialogProps,
		"open" | "onClose" | "title" | "confirmText" | "description" | "onConfirm"
	>
> = (props) => {
	return (
		<ConfirmDialog
			type="info"
			hideCancel={false}
			onCloseAutoFocus={focusActionsMenuIfFocusLost}
			{...props}
		/>
	);
};

const WorkspacePageUpdateDialogs: React.FC<
	React.ComponentProps<typeof WorkspaceUpdateDialogs>
> = (props) => {
	return (
		<WorkspaceUpdateDialogs
			onCloseAutoFocus={focusActionsMenuIfFocusLost}
			{...props}
		/>
	);
};

const WorkspacePageCancelDialog: React.FC<
	React.ComponentProps<typeof WorkspaceBuildCancelDialog>
> = ({ onConfirm, ...props }) => {
	const focusAfterConfirm = useFocusActionsMenuAfterConfirm();
	return (
		<WorkspaceBuildCancelDialog
			{...props}
			onConfirm={focusAfterConfirm.trackConfirm(onConfirm)}
			onCloseAutoFocus={focusAfterConfirm.onCloseAutoFocus}
		/>
	);
};

const WorkspacePageEphemeralParametersDialog: React.FC<
	React.ComponentProps<typeof EphemeralParametersDialog>
> = ({ onContinue, ...props }) => {
	const focusAfterConfirm = useFocusActionsMenuAfterConfirm();
	return (
		<EphemeralParametersDialog
			{...props}
			onContinue={focusAfterConfirm.trackConfirm(onContinue)}
			onCloseAutoFocus={focusAfterConfirm.onCloseAutoFocus}
		/>
	);
};

const focusActionsMenu = () => {
	document
		.querySelector<HTMLElement>('[aria-controls="workspace-options"]')
		?.focus();
};

// Confirming Restart or Update unmounts the button that opened the dialog, so
// fall back to the workspace actions menu. The timeout runs after
// DialogContent's own focus return, which handles Escape and Cancel.
const focusActionsMenuIfFocusLost = () => {
	setTimeout(() => {
		if (document.activeElement === document.body) {
			focusActionsMenu();
		}
	});
};

// After Cancel build or an ephemeral start is confirmed, the opener unmounts
// only once the next status arrives, so focus the actions menu instead. Skip it
// when the confirm opened another dialog (ephemeral parameters, then Restart).
const useFocusActionsMenuAfterConfirm = () => {
	const confirmed = useRef(false);
	return {
		trackConfirm: (action: () => void) => () => {
			confirmed.current = true;
			action();
		},
		onCloseAutoFocus: (event: Event) => {
			if (!confirmed.current) {
				return;
			}
			confirmed.current = false;
			event.preventDefault();
			setTimeout(() => {
				if (!document.querySelector('[role="dialog"]')) {
					focusActionsMenu();
				}
			});
		},
	};
};

// You can see the favicon designs here: https://www.figma.com/file/YIGBkXUcnRGz2ZKNmLaJQf/Coder-v2-Design?node-id=560%3A620
type FaviconType =
	| "favicon"
	| "favicon-success"
	| "favicon-error"
	| "favicon-warning"
	| "favicon-running";

const getFaviconByStatus = (build: TypesGen.WorkspaceBuild): FaviconType => {
	switch (build.status) {
		case undefined:
			return "favicon";
		case "running":
			return "favicon-success";
		case "starting":
			return "favicon-running";
		case "stopping":
			return "favicon-running";
		case "stopped":
			return "favicon";
		case "deleting":
			return "favicon";
		case "deleted":
			return "favicon";
		case "canceling":
			return "favicon-warning";
		case "canceled":
			return "favicon";
		case "failed":
			return "favicon-error";
		case "pending":
			return "favicon";
	}
};
