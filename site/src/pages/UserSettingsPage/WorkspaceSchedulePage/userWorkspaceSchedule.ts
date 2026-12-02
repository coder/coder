import type { UserDefaultWorkspaceSchedule } from "#/api/typesGenerated";
import {
	daysSummary,
	formatStartTime,
} from "#/modules/workspaces/WorkspaceSchedule/workspaceSchedule";
import {
	defaultSchedule,
	scheduleToAutostart,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/schedule";
import { ttlMsToAutostop } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/ttl";
import type { WorkspaceScheduleFormValues } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/WorkspaceScheduleForm";

/** Form values for a saved default, filling unset parts with defaults. */
export const scheduleToFormValues = (
	schedule: UserDefaultWorkspaceSchedule,
): WorkspaceScheduleFormValues => {
	const autostart = scheduleToAutostart(schedule.autostart_schedule);
	const autostop = ttlMsToAutostop(schedule.ttl_ms);
	return {
		...(autostart.autostartEnabled
			? autostart
			: { ...defaultSchedule(), autostartEnabled: false }),
		autostopEnabled: autostop.autostopEnabled,
		ttl: autostop.autostopEnabled ? autostop.ttl : 8,
	};
};

/** One-line description of a saved default schedule. */
export const scheduleSummary = (
	schedule: UserDefaultWorkspaceSchedule,
): string => {
	if (!schedule.set) {
		return "You haven't set a default schedule yet. New workspaces use their template's schedule.";
	}
	const values = scheduleToFormValues(schedule);
	const starts = values.autostartEnabled
		? `Starts at ${formatStartTime(values.startTime)} ${daysSummary(values, "long")}.`
		: "Doesn't start automatically.";
	const stops = values.autostopEnabled
		? `Stops after ${values.ttl} ${values.ttl === 1 ? "hour" : "hours"}.`
		: "Stops after the template default.";
	return `${starts} ${stops}`;
};
