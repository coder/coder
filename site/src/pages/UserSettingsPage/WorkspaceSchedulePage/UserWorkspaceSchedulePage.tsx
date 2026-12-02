import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	updateUserDefaultWorkspaceSchedule,
	userDefaultWorkspaceSchedule,
} from "#/api/queries/settings";
import { workspaces } from "#/api/queries/workspaces";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderDocsLink,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { toast } from "#/components/Toaster/toast";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { docs } from "#/utils/docs";
import { pageTitle } from "#/utils/page";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";
import { scheduleSummary } from "./userWorkspaceSchedule";

const UserWorkspaceSchedulePage: React.FC = () => {
	const { user: me } = useAuthenticated();
	const queryClient = useQueryClient();
	const scheduleQuery = useQuery(userDefaultWorkspaceSchedule(me.id));
	const workspacesQuery = useQuery(workspaces({ q: "owner:me" }));
	const error = scheduleQuery.error ?? workspacesQuery.error;
	const updateMutation = useMutation(
		updateUserDefaultWorkspaceSchedule(me.id, queryClient),
	);

	return (
		<>
			<title>{pageTitle("Workspace schedule", "Settings")}</title>
			<SettingsHeader>
				<SettingsHeaderTitle>Workspace schedule</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Set when your workspaces start and stop automatically. A template can
					override it.{" "}
					<SettingsHeaderDocsLink
						href={docs(
							"/workspaces/workspace-scheduling#default-workspace-schedule",
						)}
						context="about workspace schedules"
					/>
				</SettingsHeaderDescription>
			</SettingsHeader>

			{error ? (
				<ErrorAlert error={error} />
			) : !scheduleQuery.data || !workspacesQuery.data ? (
				<Loader />
			) : (
				<div className="flex flex-col gap-4">
					<Alert severity="info" role="status" className="rounded-md">
						{scheduleSummary(scheduleQuery.data)}
					</Alert>
					<UserWorkspaceScheduleForm
						schedule={scheduleQuery.data}
						workspaces={workspacesQuery.data.workspaces}
						isSubmitting={updateMutation.isPending}
						submitError={updateMutation.error}
						onSubmit={(request, { onSuccess }) => {
							updateMutation.mutate(request, {
								onSuccess: () => {
									toast.success("Workspace schedule updated.");
									onSuccess();
								},
							});
						}}
					/>
				</div>
			)}
		</>
	);
};

export default UserWorkspaceSchedulePage;
