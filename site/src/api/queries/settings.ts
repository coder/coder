import type { QueryClient, QueryOptions } from "react-query";
import { API } from "#/api/api";
import { invalidateWorkspaceListQueries } from "#/api/queries/workspaces";
import type {
	UpdateUserDefaultWorkspaceScheduleRequest,
	UpdateUserQuietHoursScheduleRequest,
	UserDefaultWorkspaceSchedule,
	UserQuietHoursScheduleResponse,
} from "#/api/typesGenerated";

const userQuietHoursScheduleKey = (userId: string) => [
	"settings",
	userId,
	"quietHours",
];

export const userQuietHoursSchedule = (userId: string) => {
	return {
		queryKey: userQuietHoursScheduleKey(userId),
		queryFn: () => API.getUserQuietHoursSchedule(userId),
	} satisfies QueryOptions<UserQuietHoursScheduleResponse>;
};

export const updateUserQuietHoursSchedule = (
	userId: string,
	queryClient: QueryClient,
) => {
	return {
		mutationFn: (request: UpdateUserQuietHoursScheduleRequest) =>
			API.updateUserQuietHoursSchedule(userId, request),
		onSuccess: async () => {
			await queryClient.invalidateQueries({
				queryKey: userQuietHoursScheduleKey(userId),
			});
		},
	};
};

export const userDefaultWorkspaceScheduleKey = (userId: string) => [
	"settings",
	userId,
	"defaultWorkspaceSchedule",
];

export const userDefaultWorkspaceSchedule = (userId: string) => {
	return {
		queryKey: userDefaultWorkspaceScheduleKey(userId),
		queryFn: () => API.getUserDefaultWorkspaceSchedule(userId),
	} satisfies QueryOptions<UserDefaultWorkspaceSchedule>;
};

export const updateUserDefaultWorkspaceSchedule = (
	userId: string,
	queryClient: QueryClient,
) => {
	return {
		mutationFn: (request: UpdateUserDefaultWorkspaceScheduleRequest) =>
			API.updateUserDefaultWorkspaceSchedule(userId, request),
		// Autosaves run one at a time, so an older save can't land last.
		scope: { id: `user-default-workspace-schedule-${userId}` },
		onSuccess: async (
			_: UserDefaultWorkspaceSchedule,
			request: UpdateUserDefaultWorkspaceScheduleRequest,
		) => {
			await queryClient.invalidateQueries({
				queryKey: userDefaultWorkspaceScheduleKey(userId),
			});
			if (request.apply_to_existing_workspaces) {
				await invalidateWorkspaceListQueries(queryClient);
			}
		},
	};
};
