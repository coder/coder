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
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { toast } from "#/components/Toaster/toast";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { pageTitle } from "#/utils/page";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";
import { scheduleSummary } from "./userWorkspaceSchedule";

const UserWorkspaceSchedulePage: React.FC = () => {
	const { user: me } = useAuthenticated();
	const queryClient = useQueryClient();
	const scheduleQuery = useQuery(userDefaultWorkspaceSchedule(me.id));
	const workspacesQuery = useQuery(workspaces({ q: "owner:me" }));
	const error = scheduleQuery.error ?? workspacesQuery.error;
	const saveSchedule = updateUserDefaultWorkspaceSchedule(me.id, queryClient);
	const updateMutation = useMutation({
		...saveSchedule,
		// Set here rather than in mutate(), so the toast still shows when the
		// user leaves the page before a delayed save finishes.
		onSuccess: async (schedule, request) => {
			toast.success("Workspace schedule saved.");
			await saveSchedule.onSuccess(schedule, request);
		},
	});

	return (
		<>
			<title>{pageTitle("Workspace schedule", "Settings")}</title>
			<SettingsHeader className="pb-3">
				<SettingsHeaderTitle>Workspace schedule</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Set when your workspaces start and stop automatically. A template will
					override it.
				</SettingsHeaderDescription>
			</SettingsHeader>

			{error && <ErrorAlert error={error} className="mb-4" />}
			{scheduleQuery.isLoading && <Loader />}
			{scheduleQuery.data && (
				<>
					<Alert severity="info" role="status">
						{scheduleSummary(scheduleQuery.data)}
					</Alert>
					<UserWorkspaceScheduleForm
						initialSchedule={scheduleQuery.data}
						workspaces={workspacesQuery.data?.workspaces}
						now={new Date()}
						saveError={updateMutation.error}
						onSave={(request) => updateMutation.mutate(request)}
					/>
				</>
			)}
		</>
	);
};

export default UserWorkspaceSchedulePage;
