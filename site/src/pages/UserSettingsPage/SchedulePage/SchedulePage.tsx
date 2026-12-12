import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	updateUserQuietHoursSchedule,
	userQuietHoursSchedule,
} from "#/api/queries/settings";
import type { UserQuietHoursScheduleResponse } from "#/api/typesGenerated";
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
import { ScheduleForm } from "./ScheduleForm";

const SchedulePage: React.FC = () => {
	const { user: me } = useAuthenticated();
	const queryClient = useQueryClient();

	const {
		data: quietHoursSchedule,
		error,
		isLoading,
		isError,
	} = useQuery(userQuietHoursSchedule(me.id));

	const {
		mutate: onSubmit,
		error: submitError,
		isPending: mutationLoading,
	} = useMutation(updateUserQuietHoursSchedule(me.id, queryClient));

	const title = <title>{pageTitle("Quiet hours", "Settings")}</title>;

	if (isLoading) {
		return (
			<>
				{title}
				<Loader />
			</>
		);
	}

	if (isError) {
		return (
			<>
				{title}
				<ErrorAlert error={error} />
			</>
		);
	}

	return (
		<>
			{title}
			<SettingsHeader>
				<SettingsHeaderTitle>Quiet hours</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Workspaces may be automatically updated during your quiet hours, as
					configured by your administrators.
				</SettingsHeaderDescription>
			</SettingsHeader>
			<ScheduleForm
				isLoading={mutationLoading}
				initialValues={quietHoursSchedule as UserQuietHoursScheduleResponse}
				submitError={submitError}
				onSubmit={(values) => {
					onSubmit(values, {
						onSuccess: () => {
							toast.success("Schedule updated successfully.");
						},
					});
				}}
			/>
		</>
	);
};

export default SchedulePage;
