import type { Workspace } from "#/api/typesGenerated";
import type { UserWorkspaceSchedule } from "#/api/userWorkspaceSchedule";
import {
	defaultSchedule,
	scheduleToAutostart,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/schedule";
import { ttlMsToAutostop } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/ttl";
import type { WorkspaceScheduleFormValues } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/WorkspaceScheduleForm";

export const DAYS = [
	["monday", "Mon", "Monday"],
	["tuesday", "Tue", "Tuesday"],
	["wednesday", "Wed", "Wednesday"],
	["thursday", "Thu", "Thursday"],
	["friday", "Fri", "Friday"],
	["saturday", "Sat", "Saturday"],
	["sunday", "Sun", "Sunday"],
] as const;

type Day = (typeof DAYS)[number][0];

export const TTL_HOURS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 16, 24];

const DEFAULT_TTL_HOURS = 8;

/** Converts a saved schedule to form values, with sensible defaults for unset parts. */
export const scheduleToFormValues = (
	schedule: UserWorkspaceSchedule,
): WorkspaceScheduleFormValues => {
	const autostart = scheduleToAutostart(schedule.autostart_schedule);
	const autostop = ttlMsToAutostop(schedule.ttl_ms ?? undefined);
	return {
		...(autostart.autostartEnabled
			? autostart
			: { ...defaultSchedule(), autostartEnabled: false }),
		autostopEnabled: autostop.autostopEnabled,
		ttl: autostop.autostopEnabled ? autostop.ttl : DEFAULT_TTL_HOURS,
	};
};

/** Formats "HH:mm" as a 12-hour time, for example "9:30 AM". */
export const formatStartTime = (time: string): string => {
	const [hh, mm] = time.split(":").map(Number);
	if (!Number.isFinite(hh) || !Number.isFinite(mm)) {
		return time;
	}
	const period = hh < 12 ? "AM" : "PM";
	return `${hh % 12 || 12}:${String(mm).padStart(2, "0")} ${period}`;
};

/** Start times in 30-minute steps, plus the current value if it is not on a step. */
export const startTimeOptions = (current: string): string[] => {
	const options = Array.from(
		{ length: 48 },
		(_, i) =>
			`${String(Math.floor(i / 2)).padStart(2, "0")}:${i % 2 ? "30" : "00"}`,
	);
	if (current && !options.includes(current)) {
		options.push(current);
		options.sort();
	}
	return options;
};

/** Groups consecutive days: "Monday to Friday", "Monday, Wednesday and Friday". */
const daysSummary = (
	values: Pick<WorkspaceScheduleFormValues, Day>,
	short = false,
): string => {
	const selected = DAYS.flatMap(([day], i) => (values[day] ? [i] : []));
	if (selected.length === 7) {
		return "every day";
	}
	const runs: [number, number][] = [];
	for (const i of selected) {
		const last = runs.at(-1);
		if (last && last[1] === i - 1) {
			last[1] = i;
		} else {
			runs.push([i, i]);
		}
	}
	const name = (i: number) => (short ? DAYS[i][1] : DAYS[i][2]);
	const parts = runs.flatMap(([a, b]) => {
		if (b - a >= 2) {
			return [`${name(a)} to ${name(b)}`];
		}
		return a === b ? [name(a)] : [name(a), name(b)];
	});
	if (parts.length < 2) {
		return parts[0] ?? "";
	}
	return `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}`;
};

/** One-line summary of a saved schedule, shown in the info banner. */
export const scheduleSummary = (
	values: WorkspaceScheduleFormValues,
): string => {
	const starts = values.autostartEnabled
		? `Starts at ${formatStartTime(values.startTime)} ${daysSummary(values)}`
		: "";
	const stops = values.autostopEnabled && values.ttl > 0;
	if (starts && stops) {
		return `${starts} and stops after ${values.ttl}h.`;
	}
	if (starts) {
		return `${starts}. Stops after the template default.`;
	}
	if (stops) {
		return `No autostart defined. Stops ${values.ttl}h after you start a workspace.`;
	}
	return "No schedule set. Each workspace uses its template's default.";
};

/** Short description of a workspace's own schedule, for the exclusions table. */
export const workspaceScheduleLabel = (workspace: Workspace): string => {
	const autostart = scheduleToAutostart(workspace.autostart_schedule);
	const autostop = ttlMsToAutostop(workspace.ttl_ms);
	const parts: string[] = [];
	if (autostart.autostartEnabled) {
		parts.push(
			`Starts ${formatStartTime(autostart.startTime)}, ${daysSummary(autostart, true)}`,
		);
	}
	if (autostop.autostopEnabled) {
		parts.push(
			parts.length
				? `stops after ${autostop.ttl}h`
				: `Stops after ${autostop.ttl}h`,
		);
	}
	return parts.length ? parts.join(", ") : "No schedule";
};
