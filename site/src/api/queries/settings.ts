import type { QueryClient, QueryOptions } from "react-query";
import { API } from "#/api/api";
import { isApiError } from "#/api/errors";
import type {
	UpdateUserQuietHoursScheduleRequest,
	UserQuietHoursScheduleResponse,
} from "#/api/typesGenerated";
import {
	getUserWorkspaceSchedule,
	updateUserWorkspaceSchedule as putUserWorkspaceSchedule,
	type UpdateUserWorkspaceScheduleRequest,
	type UserWorkspaceSchedule,
} from "#/api/userWorkspaceSchedule";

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

const userWorkspaceScheduleKey = (userId: string) => [
	"settings",
	userId,
	"workspaceSchedule",
];

const emptyUserWorkspaceSchedule: UserWorkspaceSchedule = {
	autostart_schedule: "",
	ttl_ms: null,
};

export const userWorkspaceSchedule = (userId: string) => {
	return {
		queryKey: userWorkspaceScheduleKey(userId),
		queryFn: async () => {
			try {
				return await getUserWorkspaceSchedule(userId);
			} catch (error) {
				// TODO: Remove once the backend serves this endpoint. Until then
				// a 404 means "no schedule saved", so the page stays usable.
				if (isApiError(error) && error.response.status === 404) {
					return emptyUserWorkspaceSchedule;
				}
				throw error;
			}
		},
	} satisfies QueryOptions<UserWorkspaceSchedule>;
};

export const updateUserWorkspaceSchedule = (
	userId: string,
	queryClient: QueryClient,
) => {
	return {
		mutationFn: (request: UpdateUserWorkspaceScheduleRequest) =>
			putUserWorkspaceSchedule(userId, request),
		onSuccess: async () => {
			await queryClient.invalidateQueries({
				queryKey: userWorkspaceScheduleKey(userId),
			});
		},
	};
};
