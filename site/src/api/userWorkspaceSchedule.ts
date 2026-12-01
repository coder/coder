import { API } from "./api";
import type { User } from "./typesGenerated";

// TODO: Replace with the generated types, and move the request functions into
// ApiMethods in api.ts, once the backend adds the
// /users/{user}/workspace-schedule endpoints.
export type UserWorkspaceSchedule = {
	readonly autostart_schedule: string;
	readonly ttl_ms: number | null;
};

export type UpdateUserWorkspaceScheduleRequest = {
	readonly autostart_schedule: string;
	readonly ttl_ms: number | null;
	readonly apply_to_existing_workspaces: boolean;
	readonly excluded_workspace_ids: readonly string[];
};

/** Fetches the default workspace schedule of a user. */
export const getUserWorkspaceSchedule = async (
	userId: User["id"],
): Promise<UserWorkspaceSchedule> => {
	const response = await API.getAxiosInstance().get<UserWorkspaceSchedule>(
		`/api/v2/users/${userId}/workspace-schedule`,
	);
	return response.data;
};

/** Saves the default workspace schedule of a user. */
export const updateUserWorkspaceSchedule = async (
	userId: User["id"],
	data: UpdateUserWorkspaceScheduleRequest,
): Promise<UserWorkspaceSchedule> => {
	const response = await API.getAxiosInstance().put<UserWorkspaceSchedule>(
		`/api/v2/users/${userId}/workspace-schedule`,
		data,
	);
	return response.data;
};
