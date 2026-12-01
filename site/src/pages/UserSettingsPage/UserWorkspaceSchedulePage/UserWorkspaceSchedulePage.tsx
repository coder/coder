import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	updateUserWorkspaceSchedule,
	userWorkspaceSchedule,
} from "#/api/queries/settings";
import { workspaces } from "#/api/queries/workspaces";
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
import { scheduleToFormValues } from "./workspaceSchedule";

const UserWorkspaceSchedulePage: React.FC = () => {
	const { user: me } = useAuthenticated();
	const queryClient = useQueryClient();
	const scheduleQuery = useQuery(userWorkspaceSchedule(me.id));
	const workspacesQuery = useQuery(workspaces({ q: "owner:me" }));
	const updateMutation = useMutation(
		updateUserWorkspaceSchedule(me.id, queryClient),
	);

	const error = scheduleQuery.error ?? workspacesQuery.error;
	const [saveCount, setSaveCount] = useState(0);

	return (
		<>
			<title>{pageTitle("Workspace schedule", "Settings")}</title>
			<SettingsHeader>
				<SettingsHeaderTitle>Workspace schedule</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Set when your workspaces start and stop automatically. A template will
					override it.{" "}
					<SettingsHeaderDocsLink
						href={docs("/user-guides/workspace-scheduling")}
						context="about workspace scheduling"
					/>
				</SettingsHeaderDescription>
			</SettingsHeader>

			{error ? (
				<ErrorAlert error={error} />
			) : !scheduleQuery.data || !workspacesQuery.data ? (
				<Loader />
			) : (
				<UserWorkspaceScheduleForm
					// Remounts after a save, or when a refetch returns a different
					// schedule, but not on a background refetch of the same schedule.
					key={`${saveCount}|${scheduleQuery.data.autostart_schedule}|${scheduleQuery.data.ttl_ms}`}
					initialValues={scheduleToFormValues(scheduleQuery.data)}
					workspaces={workspacesQuery.data.workspaces}
					isSubmitting={updateMutation.isPending}
					submitError={updateMutation.error}
					onSubmit={(request) => {
						updateMutation.mutate(request, {
							onSuccess: () => {
								toast.success("Workspace schedule updated.");
								setSaveCount((count) => count + 1);
							},
						});
					}}
				/>
			)}
		</>
	);
};

export default UserWorkspaceSchedulePage;
