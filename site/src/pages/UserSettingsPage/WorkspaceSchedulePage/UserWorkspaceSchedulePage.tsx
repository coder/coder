import { useQuery } from "react-query";
import { userDefaultWorkspaceSchedule } from "#/api/queries/settings";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderDocsLink,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { docs } from "#/utils/docs";
import { pageTitle } from "#/utils/page";
import { scheduleSummary } from "./userWorkspaceSchedule";

const UserWorkspaceSchedulePage: React.FC = () => {
	const { user: me } = useAuthenticated();
	const scheduleQuery = useQuery(userDefaultWorkspaceSchedule(me.id));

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

			{scheduleQuery.error ? (
				<ErrorAlert error={scheduleQuery.error} />
			) : !scheduleQuery.data ? (
				<Loader />
			) : (
				<Alert severity="info" role="status" className="rounded-md">
					{scheduleSummary(scheduleQuery.data)}
				</Alert>
			)}
		</>
	);
};

export default UserWorkspaceSchedulePage;
