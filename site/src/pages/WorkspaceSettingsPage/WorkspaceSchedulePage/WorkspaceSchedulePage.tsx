import dayjs from "dayjs";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { useNavigate, useParams } from "react-router";
import { API } from "#/api/api";
import { getErrorDetail } from "#/api/errors";
import {
	userDefaultWorkspaceSchedule,
	userDefaultWorkspaceScheduleKey,
} from "#/api/queries/settings";
import { templateByName } from "#/api/queries/templates";
import { workspaceByOwnerAndNameKey } from "#/api/queries/workspaces";
import type * as TypesGen from "#/api/typesGenerated";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { ConfirmDialog } from "#/components/Dialog/ConfirmDialog/ConfirmDialog";
import { Link } from "#/components/Link/Link";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { toast } from "#/components/Toaster/toast";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import {
	scheduleChanged,
	scheduleToAutostart,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/schedule";
import { ttlMsToAutostop } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/ttl";
import { docs } from "#/utils/docs";
import { pageTitle } from "#/utils/page";
import { useWorkspaceSettings } from "../useWorkspaceSettings";
import {
	formValuesToAutostartRequest,
	formValuesToTTLRequest,
} from "./formToRequest";
import { WorkspaceScheduleForm } from "./WorkspaceScheduleForm";

const WorkspaceSchedulePage: React.FC = () => {
	const params = useParams() as { username: string; workspace: string };
	const navigate = useNavigate();
	const username = params.username.replace("@", "");
	const workspaceName = params.workspace;
	const queryClient = useQueryClient();
	const { permissions, workspace } = useWorkspaceSettings();
	const { user: me } = useAuthenticated();
	const { data: template, error: getTemplateError } = useQuery(
		templateByName(workspace.organization_id, workspace.template_name),
	);
	// The source choice only offers the signed-in user's own default. When it
	// fails to load, the page edits a custom schedule as before.
	const accountDefaultQuery = useQuery({
		...userDefaultWorkspaceSchedule(workspace.owner_id),
		enabled: workspace.owner_id === me.id,
	});
	const accountDefault = accountDefaultQuery.data;
	const followsDefault = Boolean(
		accountDefault?.linked_workspace_ids.includes(workspace.id),
	);
	const submitScheduleMutation = useMutation({
		mutationFn: submitSchedule,
		onSuccess: async () => {
			await queryClient.invalidateQueries({
				queryKey: workspaceByOwnerAndNameKey(
					params.username.replace(/^@/, ""),
					params.workspace,
				),
			});
			await queryClient.invalidateQueries({
				queryKey: userDefaultWorkspaceScheduleKey(workspace.owner_id),
			});
			toast.success(
				`Schedule for workspace "${workspaceName}" updated successfully.`,
			);
		},
		onError: (error) =>
			toast.error(
				`Failed to update schedule for workspace "${workspaceName}".`,
				{
					description: getErrorDetail(error),
				},
			),
	});
	const error = getTemplateError;
	const isLoading = !template || accountDefaultQuery.isLoading;

	const [isConfirmingApply, setIsConfirmingApply] = useState(false);
	const { mutate: restartWorkspace } = useMutation({
		mutationFn: () => API.restartWorkspace({ workspace }),
	});

	return (
		<div className="flex flex-col gap-12">
			<title>{pageTitle(workspaceName, "Schedule")}</title>

			<SettingsHeader>
				<SettingsHeaderTitle>Schedule</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Configure when this workspace starts and stops automatically.
				</SettingsHeaderDescription>
			</SettingsHeader>

			{error && <ErrorAlert error={error} />}

			{isLoading && <Loader />}

			{permissions && !permissions.updateWorkspace && (
				<Alert severity="error">
					You don&apos;t have permissions to update the schedule for this
					workspace.
				</Alert>
			)}

			{template &&
				!accountDefaultQuery.isLoading &&
				(workspace.is_prebuild ? (
					<Alert severity="info">
						Prebuilt workspaces ignore workspace-level scheduling until they are
						claimed. For prebuilt workspace specific scheduling refer to the{" "}
						<Link
							title="Prebuilt workspaces scheduling"
							href={docs(
								"/templates/extending-templates/prebuilt-workspaces#scheduling",
							)}
							target="_blank"
							rel="noreferrer"
						>
							prebuilt workspaces scheduling
						</Link>{" "}
						documentation page.
					</Alert>
				) : (
					<WorkspaceScheduleForm
						template={template}
						error={submitScheduleMutation.error}
						initialValues={{
							...getAutostart(workspace),
							...getAutostop(workspace),
						}}
						isLoading={submitScheduleMutation.isPending}
						defaultTTL={dayjs.duration(template.default_ttl_ms, "ms").asHours()}
						scheduleSource={accountDefault && { accountDefault, workspace }}
						onCancel={() => {
							navigate(`/@${username}/${workspaceName}`);
						}}
						onSubmit={async (values, source) => {
							const data = {
								workspace,
								followDefault: source === "default",
								autostart: formValuesToAutostartRequest(values),
								ttl: formValuesToTTLRequest(values),
								// Saving a custom schedule unlinks a workspace that
								// follows the account default.
								autostartChanged:
									followsDefault ||
									scheduleChanged(getAutostart(workspace), values),
								autostopChanged: scheduleChanged(
									getAutostop(workspace),
									values,
								),
							};

							await submitScheduleMutation.mutateAsync(data);

							// A running build's autostop deadline is calculated when the
							// build starts, so updating the TTL does not retroactively
							// change it. Prompt the user to restart so the new value takes
							// effect immediately, but only when all of the following hold:
							//   - autostop actually changed (toggled or new TTL value),
							//   - autostop is enabled after the change; disabling clears the
							//     running build's deadline server-side, so no restart is
							//     needed, and
							//   - the workspace is running; a stopped workspace picks up the
							//     new value on its next start.
							if (
								!data.followDefault &&
								data.autostopChanged &&
								values.autostopEnabled &&
								workspace.latest_build.status === "running"
							) {
								setIsConfirmingApply(true);
							}
						}}
					/>
				))}

			<ConfirmDialog
				open={isConfirmingApply}
				title="Restart workspace?"
				description="Would you like to restart your workspace now to apply your new autostop setting, or let it apply after your next workspace start?"
				confirmText="Restart"
				cancelText="Apply later"
				hideCancel={false}
				onConfirm={() => {
					restartWorkspace();
					navigate(`/@${username}/${workspaceName}`);
				}}
				onClose={() => {
					// Keep the user on the schedule page; the saved value still
					// applies on the next workspace start.
					setIsConfirmingApply(false);
				}}
			/>
		</div>
	);
};

const getAutostart = (workspace: TypesGen.Workspace) =>
	scheduleToAutostart(workspace.autostart_schedule);

const getAutostop = (workspace: TypesGen.Workspace) =>
	ttlMsToAutostop(workspace.ttl_ms);

type SubmitScheduleData = {
	workspace: TypesGen.Workspace;
	followDefault: boolean;
	autostart: TypesGen.UpdateWorkspaceAutostartRequest;
	autostartChanged: boolean;
	ttl: TypesGen.UpdateWorkspaceTTLRequest;
	autostopChanged: boolean;
};

const submitSchedule = async (data: SubmitScheduleData) => {
	const { autostartChanged, workspace, autostart, autostopChanged, ttl } = data;
	if (data.followDefault) {
		return API.putWorkspaceDefaultSchedule(workspace.id);
	}
	const actions: Promise<void>[] = [];

	if (autostartChanged) {
		actions.push(API.putWorkspaceAutostart(workspace.id, autostart));
	}

	if (autostopChanged) {
		actions.push(API.putWorkspaceAutostop(workspace.id, ttl));
	}

	return Promise.all(actions);
};

export default WorkspaceSchedulePage;
