import dayjs, { type Dayjs } from "dayjs";
import duration from "dayjs/plugin/duration";
import relativeTimePlugin from "dayjs/plugin/relativeTime";
import timezone from "dayjs/plugin/timezone";
import utc from "dayjs/plugin/utc";
import humanizeDuration from "humanize-duration";

// Load required plugins
dayjs.extend(duration);
dayjs.extend(relativeTimePlugin);
dayjs.extend(utc);
dayjs.extend(timezone);

// Time conversion constants
const TIME_CONSTANTS = {
	MS_PER_SECOND: 1000,
	MS_PER_MINUTE: 60 * 1000,
	MS_PER_HOUR: 60 * 60 * 1000,
	MS_PER_DAY: 24 * 60 * 60 * 1000,
	NS_PER_MS: 1e6,
	SECONDS_PER_MINUTE: 60,
	MINUTES_PER_HOUR: 60,
	HOURS_PER_DAY: 24,
};

export type TimeUnit = "days" | "hours";

/** Returns undefined for a missing or unparsable date string. */
export const parseDate = (value: string | undefined): Date | undefined => {
	if (!value) {
		return undefined;
	}
	const date = new Date(value);
	return Number.isNaN(date.getTime()) ? undefined : date;
};

const parseInstant = (timestamp: string) => {
	const match = timestamp.match(/^(.*?)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)$/);
	if (!match) {
		const epochMs = Date.parse(timestamp);
		return Number.isNaN(epochMs) ? undefined : { epochMs, fractionalNanos: 0 };
	}

	const [, timestampWithoutFraction, fractionalSeconds = "", timezone] = match;
	const epochMs = Date.parse(`${timestampWithoutFraction}${timezone}`);
	if (Number.isNaN(epochMs)) {
		return undefined;
	}
	return {
		epochMs,
		fractionalNanos: Number(fractionalSeconds.slice(0, 9).padEnd(9, "0")),
	};
};

/**
 * Orders two server timestamps down to the nanosecond, which Date.parse
 * rounds to the millisecond. Values that do not parse compare as strings.
 */
export const compareTimestamps = (a: string, b: string): number => {
	const parsedA = parseInstant(a);
	const parsedB = parseInstant(b);
	if (!parsedA || !parsedB) {
		return a.localeCompare(b);
	}
	if (parsedA.epochMs !== parsedB.epochMs) {
		return parsedA.epochMs - parsedB.epochMs;
	}
	return parsedA.fractionalNanos - parsedB.fractionalNanos;
};

type DateTimeInput = Date | string | number | Dayjs | null | undefined;

// Standard format strings
// https://day.js.org/docs/en/display/format
export const DATE_FORMAT = {
	ISO_DATE: "YYYY-MM-DD",
	ISO_DATETIME: "YYYY-MM-DD HH:mm:ss",
	ISO_DATETIME_MINUTE: "YYYY-MM-DD HH:mm",
	FULL_DATE: "MMMM D, YYYY",
	MEDIUM_DATE: "MMM D, YYYY",
	FULL_DATETIME: "MMMM D, YYYY h:mm A",
	SHORT_DATE: "MM/DD/YYYY",
	TIME_24H: "HH:mm:ss",
	TIME_24H_MINUTE: "HH:mm",
	TIME_12H: "h:mm A",
	UTC_OFFSET: "Z",
} as const;

// Format functions
export function formatDateTime(
	date: DateTimeInput,
	format: string = DATE_FORMAT.ISO_DATETIME,
) {
	return dayjs(date).format(format);
}

const defaultDateLocaleOptions: Intl.DateTimeFormatOptions = {
	second: "2-digit",
	minute: "2-digit",
	hour: "2-digit",
	day: "numeric",
	month: "short",
	year: "numeric",
};

export function formatDate(
	date: Date,
	options?: { locale?: Intl.LocalesArgument } & Intl.DateTimeFormatOptions,
) {
	return date.toLocaleDateString(options?.locale, {
		...defaultDateLocaleOptions,
		...options,
	});
}

// Duration functions
export function humanDuration(durationInMs: number) {
	return humanizeDuration(durationInMs, {
		conjunction: " and ",
		serialComma: false,
		round: true,
		units: ["y", "mo", "w", "d", "h", "m", "s", "ms"],
		largest: 3,
	});
}

/**
 * Compact duration for tight UI like a live elapsed counter:
 * "7s", "1m 5s", "1h 2m". Rounds to whole seconds.
 */
export const humanDurationShort = humanizeDuration.humanizer({
	language: "shortEn",
	languages: { shortEn: { h: () => "h", m: () => "m", s: () => "s" } },
	units: ["h", "m", "s"],
	largest: 2,
	round: true,
	spacer: "",
	delimiter: " ",
});

export function durationInHours(durationMs: number): number {
	return durationMs / TIME_CONSTANTS.MS_PER_HOUR;
}

export function durationInDays(durationMs: number): number {
	return durationMs / TIME_CONSTANTS.MS_PER_DAY;
}

export function suggestedTimeUnit(duration: number): TimeUnit {
	if (duration === 0) {
		return "hours";
	}

	return Number.isInteger(durationInDays(duration)) ? "days" : "hours";
}

// Relative time functions
export function relativeTime(date: DateTimeInput) {
	return dayjs(date).fromNow();
}

/**
 * Returns a compact relative time string like "now", "5m", "2h",
 * "3d", "1w", "2mo", or "1y". Useful for tight UI spaces like
 * sidebar timestamps.
 */
export function shortRelativeTime(date: DateTimeInput): string {
	const now = dayjs();
	const then = dayjs(date);
	const diffSeconds = now.diff(then, "second");

	if (diffSeconds < 60) {
		return "now";
	}
	const diffMinutes = now.diff(then, "minute");
	if (diffMinutes < 60) {
		return `${diffMinutes}m`;
	}
	const diffHours = now.diff(then, "hour");
	if (diffHours < 24) {
		return `${diffHours}h`;
	}
	const diffDays = now.diff(then, "day");
	if (diffDays < 7) {
		return `${diffDays}d`;
	}
	const diffWeeks = now.diff(then, "week");
	if (diffWeeks < 5) {
		return `${diffWeeks}w`;
	}
	const diffMonths = now.diff(then, "month");
	if (diffMonths < 12) {
		return `${diffMonths}mo`;
	}
	const diffYears = now.diff(then, "year");
	return `${diffYears}y`;
}

export function relativeTimeWithoutSuffix(date: DateTimeInput) {
	return dayjs(date).fromNow(true);
}

export function timeFrom(
	date: DateTimeInput,
	referenceDate: DateTimeInput = new Date(),
) {
	return dayjs(date).from(dayjs(referenceDate));
}

// Time manipulation functions
export function addTime(
	date: DateTimeInput,
	amount: number,
	unit: dayjs.ManipulateType,
) {
	return dayjs(date).add(amount, unit).toDate();
}

export function subtractTime(
	date: DateTimeInput,
	amount: number,
	unit: dayjs.ManipulateType,
) {
	return dayjs(date).subtract(amount, unit).toDate();
}

export function startOfDay(date: DateTimeInput) {
	return dayjs(date).startOf("day").toDate();
}

export function startOfHour(date: DateTimeInput) {
	return dayjs(date).startOf("hour").toDate();
}

export function daysAgo(count: number) {
	return dayjs().subtract(count, "day").toISOString();
}

// Date comparison functions
export function isAfter(date1: DateTimeInput, date2: DateTimeInput) {
	return dayjs(date1).isAfter(dayjs(date2));
}
