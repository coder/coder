import type {
	UserDefaultWorkspaceSchedule,
	Workspace,
} from "#/api/typesGenerated";
import {
	daysSummary,
	formatHours,
	formatStartTime,
} from "#/modules/workspaces/WorkspaceSchedule/workspaceSchedule";
import {
	defaultSchedule,
	scheduleToAutostart,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/schedule";
import { ttlMsToAutostop } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/ttl";
import type { WorkspaceScheduleFormValues } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/WorkspaceScheduleForm";

/**
 * Form values for a saved default. A switched-off part keeps usable values,
 * so turning its switch on shows a complete schedule.
 */
export const scheduleToFormValues = (
	schedule: UserDefaultWorkspaceSchedule,
): WorkspaceScheduleFormValues => {
	const autostart = scheduleToAutostart(schedule.autostart_schedule);
	const autostop = ttlMsToAutostop(schedule.ttl_ms);
	return {
		...(autostart.autostartEnabled
			? autostart
			: { autostartEnabled: false, ...defaultSchedule(), startTime: "09:00" }),
		autostopEnabled: autostop.autostopEnabled,
		ttl: autostop.autostopEnabled ? autostop.ttl : 8,
	};
};

/** One-line description of a saved default schedule. */
export const scheduleSummary = (
	schedule: UserDefaultWorkspaceSchedule,
): string => {
	const values = scheduleToFormValues(schedule);
	const starts = `Starts at ${formatStartTime(values.startTime)} ${daysSummary(values, "long")}`;
	const hours = formatHours(values.ttl);
	if (values.autostartEnabled && values.autostopEnabled) {
		return `${starts} and stops after ${hours}.`;
	}
	if (values.autostartEnabled) {
		return `${starts}. Stops after the template default.`;
	}
	if (values.autostopEnabled) {
		return `No autostart defined. Stops ${hours} after you start a workspace.`;
	}
	return "No schedule set. Each workspace uses its template's default.";
};

/** Short description of a workspace's own schedule, for example "Stops after 12h". */
export const workspaceScheduleLabel = (workspace: Workspace): string => {
	const autostart = scheduleToAutostart(workspace.autostart_schedule);
	const { autostopEnabled, ttl } = ttlMsToAutostop(workspace.ttl_ms);
	const parts: string[] = [];
	if (autostart.autostartEnabled) {
		parts.push(
			`Starts ${formatStartTime(autostart.startTime)}, ${daysSummary(autostart, "short")}`,
		);
	}
	if (autostopEnabled) {
		parts.push(`${parts.length ? "stops" : "Stops"} after ${ttl}h`);
	}
	return parts.length ? parts.join(", ") : "No schedule";
};
