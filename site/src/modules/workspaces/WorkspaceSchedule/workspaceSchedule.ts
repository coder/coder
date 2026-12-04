/** Days of the week, Monday first, with their form field name and labels. */
export const DAYS = [
	{ day: "monday", short: "Mon", long: "Monday" },
	{ day: "tuesday", short: "Tue", long: "Tuesday" },
	{ day: "wednesday", short: "Wed", long: "Wednesday" },
	{ day: "thursday", short: "Thu", long: "Thursday" },
	{ day: "friday", short: "Fri", long: "Friday" },
	{ day: "saturday", short: "Sat", long: "Saturday" },
	{ day: "sunday", short: "Sun", long: "Sunday" },
] as const;

export type Day = (typeof DAYS)[number]["day"];

const STOP_AFTER_HOURS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 16, 24];

/**
 * Formats "HH:mm" as a 12-hour time, for example "9:30 AM".
 * @public
 */
export const formatStartTime = (time: string): string => {
	const [hh, mm] = time.split(":").map(Number);
	if (!Number.isFinite(hh) || !Number.isFinite(mm)) {
		return time;
	}
	const period = hh < 12 ? "AM" : "PM";
	return `${hh % 12 || 12}:${String(mm).padStart(2, "0")} ${period}`;
};

/** Start times in 30-minute steps, plus the current value if it is off-step. */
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

/** Stop after hour choices, plus the current value if it is not one of them. */
export const stopAfterOptions = (current: number): number[] =>
	current > 0 && !STOP_AFTER_HOURS.includes(current)
		? [...STOP_AFTER_HOURS, current].sort((a, b) => a - b)
		: STOP_AFTER_HOURS;

/**
 * Formats a whole number of hours, for example "1 hour" or "8 hours".
 * @public
 */
export const formatHours = (hours: number): string =>
	`${hours} ${hours === 1 ? "hour" : "hours"}`;

/**
 * Adds the zone's current UTC offset, for example "Europe/Berlin (UTC +1)".
 * Returns the zone unchanged when the browser does not know it.
 */
export const formatTimezone = (timezone: string, now: Date): string => {
	try {
		const offset = new Intl.DateTimeFormat("en-US", {
			timeZone: timezone,
			timeZoneName: "shortOffset",
		})
			.formatToParts(now)
			.find((part) => part.type === "timeZoneName")
			?.value.replace(/^GMT/, "");
		return `${timezone} (UTC ${offset || "+0"})`;
	} catch {
		return timezone;
	}
};

/**
 * Names the picked days, joining runs of three or more, for example "Monday
 * to Friday" in the long format or "Mon, Wed and Fri" in the short one.
 */
export const daysSummary = (
	days: Readonly<Record<Day, boolean>>,
	format: "long" | "short",
): string => {
	const picked = DAYS.flatMap((entry, i) => (days[entry.day] ? [i] : []));
	if (picked.length === DAYS.length) {
		return "every day";
	}

	const runs: [number, number][] = [];
	for (const i of picked) {
		const last = runs.at(-1);
		if (last && last[1] === i - 1) {
			last[1] = i;
		} else {
			runs.push([i, i]);
		}
	}

	const names = runs.flatMap(([first, last]) => {
		const firstName = DAYS[first][format];
		const lastName = DAYS[last][format];
		if (last - first >= 2) {
			return [`${firstName} to ${lastName}`];
		}
		return first === last ? [firstName] : [firstName, lastName];
	});

	if (names.length < 2) {
		return names[0] ?? "";
	}
	return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
};
