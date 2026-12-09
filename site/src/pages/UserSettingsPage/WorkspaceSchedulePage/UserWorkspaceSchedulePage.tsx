import { useQuery } from "react-query";
import { userDefaultWorkspaceSchedule } from "#/api/queries/settings";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Loader } from "#/components/Loader/Loader";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { pageTitle } from "#/utils/page";
import { scheduleSummary } from "./userWorkspaceSchedule";

const UserWorkspaceSchedulePage: React.FC = () => {
	const { user: me } = useAuthenticated();
	const scheduleQuery = useQuery(userDefaultWorkspaceSchedule(me.id));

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

			{scheduleQuery.error && (
				<ErrorAlert error={scheduleQuery.error} className="mb-4" />
			)}
			{scheduleQuery.data ? (
				<Alert severity="info" role="status">
					{scheduleSummary(scheduleQuery.data)}
				</Alert>
			) : (
				!scheduleQuery.error && <Loader />
			)}
		</>
	);
};

export default UserWorkspaceSchedulePage;
