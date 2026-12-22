import cronParser from "cron-parser";
import cronstrue from "cronstrue";
import dayjs, { type Dayjs } from "dayjs";
import duration from "dayjs/plugin/duration";
import relativeTime from "dayjs/plugin/relativeTime";
import timezone from "dayjs/plugin/timezone";
import utc from "dayjs/plugin/utc";
import capitalize from "lodash/capitalize";
import {
	type Template,
	type Workspace,
	type WorkspaceBuildDeadlineChange,
	WorkspaceBuildDeadlineSourceTypes,
} from "#/api/typesGenerated";
import { HelpPopoverTitle } from "#/components/HelpPopover/HelpPopover";

// REMARK: some plugins depend on utc, so it's listed first. Otherwise they're
//         sorted alphabetically.
dayjs.extend(utc);
dayjs.extend(duration);
dayjs.extend(relativeTime);
dayjs.extend(timezone);
/**
 * @fileoverview Client-side counterpart of the coderd/autostart/schedule Go
 * package. This package is a variation on crontab that uses minute, hour and
 * day of week.
 */

/**
 * DEFAULT_TIMEZONE is the default timezone that crontab assumes unless one is
 * specified.
 */
const DEFAULT_TIMEZONE = "UTC";

/**
 * stripTimezone strips a leading timezone from a schedule string
 */
export const stripTimezone = (raw: string): string => {
	return raw.replace(/CRON_TZ=\S*\s/, "");
};

/**
 * extractTimezone returns a leading timezone from a schedule string if one is
 * specified; otherwise the specified defaultTZ
 */
export const extractTimezone = (
	raw: string,
	defaultTZ = DEFAULT_TIMEZONE,
): string => {
	const matches = raw.match(/CRON_TZ=\S*\s/g);

	if (matches && matches.length > 0) {
		return matches[0].replace(/CRON_TZ=/, "").trim();
	}
	return defaultTZ;
};

export const autostartDisplay = (schedule: string | undefined): string => {
	if (schedule) {
		return (
			cronstrue
				.toString(stripTimezone(schedule), {
					throwExceptionOnParseError: false,
				})
				// We don't want to keep the At because it is on the label
				.replace("At", "")
		);
	}
	return "Manual";
};

/** Formats the stop time and tooltip for a running workspace. */
export const autostopDisplay = ({
	deadline,
	requiredStopAt,
	autostopEnabled,
	template,
	change,
}: {
	deadline: Dayjs;
	requiredStopAt?: string;
	autostopEnabled: boolean;
	template: Template;
	change?: WorkspaceBuildDeadlineChange;
}) => {
	if (!requiredStopAt && deadline.isBefore(dayjs())) {
		return { message: "Workspace is shutting down" };
	}

	const stopTime = (
		<span data-pixel="ignore">
			{dayjs(requiredStopAt ?? deadline)
				.local()
				.format("MMMM D [at] h:mm A")}
		</span>
	);
	const explanation =
		change &&
		deadlineChangeMessage(
			change,
			template,
			requiredStopAt ? "the autostop deadline" : "this deadline",
		);
	let details: React.ReactNode;
	if (requiredStopAt) {
		details = (
			<>
				<HelpPopoverTitle>Upcoming stop required</HelpPopoverTitle>
				This workspace must stop by {stopTime}. Restart it before then to avoid
				interruption.
			</>
		);
	} else if (
		template.autostop_requirement &&
		template.allow_user_autostop &&
		autostopEnabled
	) {
		details = (
			<>
				<HelpPopoverTitle>Autostop schedule</HelpPopoverTitle>
				This workspace will stop on {stopTime}. Select the deadline to open
				schedule settings.
			</>
		);
	} else {
		details = (
			<>
				<HelpPopoverTitle>Template autostop requirement</HelpPopoverTitle>
				Your template ({template.display_name || template.name}) requires this
				workspace to stop on {stopTime}.
			</>
		);
	}
	return {
		message: requiredStopAt
			? "Required to stop soon"
			: `Stop ${deadline.fromNow()}`,
		tooltip: (
			<>
				{details}
				{explanation && <span className="mt-2 block">{explanation}</span>}
			</>
		),
		danger: Boolean(requiredStopAt) || deadlineIsSoon(deadline),
	};
};

const maxNamedActivitySources = 3;
const activitySourceListFormat = new Intl.ListFormat("en-US");
const knownDeadlineSourceTypes: ReadonlySet<string> = new Set(
	WorkspaceBuildDeadlineSourceTypes,
);

function activityNames(sources: WorkspaceBuildDeadlineChange["sources"]) {
	// Different sessions can share a display name.
	const names = new Set<string>();
	for (const source of sources) {
		if (knownDeadlineSourceTypes.has(source.type)) {
			names.add(source.display_name);
		}
	}
	const items = [...names].slice(0, maxNamedActivitySources);
	if (names.size > items.length) {
		items.push(`${names.size - items.length} more`);
	}
	return activitySourceListFormat.format(items);
}

/** Explains the last deadline change, or just when it happened if the reason is unknown. */
export const deadlineChangeMessage = (
	change: WorkspaceBuildDeadlineChange,
	template: Pick<Template, "name" | "display_name">,
	deadlineName = "this deadline",
): string | undefined => {
	if (!change.changed_at) {
		return undefined;
	}
	const when = dayjs(change.changed_at).fromNow();
	const actor = change.changed_by?.username ?? "A user";
	switch (change.reason) {
		case "build":
			return change.changed_by
				? `${change.changed_by.username} started this build ${when}.`
				: undefined;
		case "activity": {
			const names = activityNames(change.sources) || "Activity";
			return `${names} extended ${deadlineName} ${when}.`;
		}
		case "user_changed":
			return `${actor} changed ${deadlineName} ${when}.`;
		case "autostop_disabled":
			return `${actor} turned off autostop ${when}.`;
		case "template_schedule": {
			const name = template.display_name || template.name;
			return change.changed_by
				? `${actor} changed the schedule for ${name} ${when}.`
				: `The schedule for ${name} changed ${when}.`;
		}
		default:
			return `${capitalize(deadlineName)} last changed ${when}.`;
	}
};

const deadlineIsSoon = (deadline: Dayjs, now = dayjs()) =>
	deadline.isBefore(now.add(1, "hour"));

/** Whether the workspace's deadline is less than one hour away. */
export const isShutdownSoon = (
	workspace: Workspace,
	now: Dayjs = dayjs(),
): boolean => {
	const deadline = workspace.latest_build.deadline;
	if (!deadline) {
		return false;
	}
	return deadlineIsSoon(dayjs(deadline), now);
};

/**
 * Whether the template's autostop requirement stops the workspace in less
 * than two hours.
 */
export const isRequiredStopSoon = (
	workspace: Workspace,
	now: Dayjs = dayjs(),
): boolean => {
	const maxDeadline = workspace.latest_build.max_deadline;
	return (
		Boolean(maxDeadline) && dayjs(maxDeadline).isBefore(now.add(2, "hour"))
	);
};

export const deadlineExtensionMin = dayjs.duration(30, "minutes");
export const deadlineExtensionMax = dayjs.duration(24, "hours");

/**
 * Depends on the time the workspace was last updated and a global constant.
 * @param ws workspace
 * @returns the latest datetime at which the workspace can be automatically shut down.
 */
export function getMaxDeadline(ws: Workspace | undefined): dayjs.Dayjs {
	// note: we count runtime from updated_at as started_at counts from the start of
	// the workspace build process, which can take a while.
	if (ws === undefined) {
		throw new Error(
			"Cannot calculate max deadline because workspace is undefined",
		);
	}
	const startedAt = dayjs(ws.latest_build.updated_at);
	return startedAt.add(deadlineExtensionMax);
}

/**
 * Depends on the current time and a global constant.
 * @returns the earliest datetime at which the workspace can be automatically shut down.
 */
export function getMinDeadline(): dayjs.Dayjs {
	return dayjs().add(deadlineExtensionMin);
}

export const getDeadline = (workspace: Workspace): dayjs.Dayjs =>
	dayjs(workspace.latest_build.deadline).utc();

/**
 * Get number of hours you can add or subtract to the current deadline before hitting the max or min deadline.
 * @param deadline
 * @param workspace
 * @returns number, in hours
 */
export const getMaxDeadlineChange = (
	deadline: dayjs.Dayjs,
	extremeDeadline: dayjs.Dayjs,
): number => Math.abs(deadline.diff(extremeDeadline, "hours"));

export const validTime = (time: string): boolean => {
	return /^[0-9][0-9]:[0-9][0-9]$/.test(time);
};

export const timeToCron = (time: string, tz?: string) => {
	if (!validTime(time)) {
		throw new Error(`Invalid time: ${time}`);
	}
	const [HH, mm] = time.split(":");
	let prefix = "";
	if (tz) {
		prefix = `CRON_TZ=${tz} `;
	}
	return `${prefix}${Number(mm)} ${Number(HH)} * * *`;
};

export const quietHoursDisplay = (
	browserLocale: string,
	time: string,
	tz: string,
	now: Date | undefined,
): string => {
	if (!validTime(time)) {
		return "Invalid time";
	}

	// The cron-parser package doesn't accept a timezone in the cron string, but
	// accepts it as an option.
	const cron = timeToCron(time);
	const parsed = cronParser.parseExpression(cron, {
		currentDate: now,
		iterator: false,
		utc: false,
		tz,
	});

	const today = dayjs(now).tz(tz);
	const day = dayjs(parsed.next().toDate()).tz(tz);

	const formattedTime = new Intl.DateTimeFormat(browserLocale, {
		hour: "numeric",
		minute: "numeric",
		timeZone: tz,
	}).format(day.toDate());

	let display = formattedTime;

	if (day.isSame(today, "day")) {
		display += " today";
	} else if (day.isSame(today.add(1, "day"), "day")) {
		display += " tomorrow";
	} else {
		// This case will rarely ever be hit, as we're dealing with only times and
		// not dates, but it can be hit due to mismatched browser timezone to cron
		// timezone or due to daylight savings changes.
		display += ` on ${day.format("dddd, MMMM D")}`;
	}

	display += ` (${day.from(today)}) in ${tz}`;

	return display;
};

export type TemplateAutostartRequirementDaysValue =
	| "monday"
	| "tuesday"
	| "wednesday"
	| "thursday"
	| "friday"
	| "saturday"
	| "sunday";

export type TemplateAutostopRequirementDaysValue =
	| "off"
	| "daily"
	| "saturday"
	| "sunday";

export const sortedDays = [
	"monday",
	"tuesday",
	"wednesday",
	"thursday",
	"friday",
	"saturday",
	"sunday",
] as TemplateAutostartRequirementDaysValue[];

export const calculateAutostopRequirementDaysValue = (
	value: TemplateAutostopRequirementDaysValue,
): Template["autostop_requirement"]["days_of_week"] => {
	switch (value) {
		case "daily":
			return [
				"monday",
				"tuesday",
				"wednesday",
				"thursday",
				"friday",
				"saturday",
				"sunday",
			];
		case "saturday":
			return ["saturday"];
		case "sunday":
			return ["sunday"];
	}

	return [];
};
