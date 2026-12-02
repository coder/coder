/** Days of the week, Monday first: form field name, short and long label. */
export const DAYS = [
	["monday", "Mon", "Monday"],
	["tuesday", "Tue", "Tuesday"],
	["wednesday", "Wed", "Wednesday"],
	["thursday", "Thu", "Thursday"],
	["friday", "Fri", "Friday"],
	["saturday", "Sat", "Saturday"],
	["sunday", "Sun", "Sunday"],
] as const;

export type Day = (typeof DAYS)[number][0];

const AUTOSTOP_HOURS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 16, 24];

/** Formats "HH:mm" as a 12-hour time, for example "9:30 AM". */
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

/** Autostop hour choices, plus the current value if it is not one of them. */
export const autostopHoursOptions = (current: number): number[] =>
	current > 0 && !AUTOSTOP_HOURS.includes(current)
		? [...AUTOSTOP_HOURS, current].sort((a, b) => a - b)
		: AUTOSTOP_HOURS;

/** Short timezone name such as "CST", or "" when the zone is unknown. */
export const timezoneAbbreviation = (timezone: string): string => {
	try {
		const parts = new Intl.DateTimeFormat("en-US", {
			timeZone: timezone,
			timeZoneName: "short",
		}).formatToParts(new Date());
		return parts.find((part) => part.type === "timeZoneName")?.value ?? "";
	} catch {
		return "";
	}
};

/** Names non-empty allowed days, for example "weekdays" or "Monday and Friday". */
export const allowedDaysPhrase = (allowedDays: readonly string[]): string => {
	const names = DAYS.filter(([day]) => allowedDays.includes(day)).map(
		([, , long]) => long,
	);
	if (names.length === 5 && names.at(-1) === "Friday") {
		return "weekdays";
	}
	return names.length < 2
		? names.join("")
		: `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
};

/** Groups consecutive days, for example "Monday to Friday" or "Mon-Fri". */
export const daysSummary = (
	days: Readonly<Record<Day, boolean>>,
	format: "long" | "short",
): string => {
	const picked = DAYS.flatMap(([day], i) => (days[day] ? [i] : []));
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
	const name = (i: number) => DAYS[i][format === "long" ? 2 : 1];
	const parts = runs.flatMap(([first, last]) => {
		if (last - first < 2) {
			return first === last ? [name(first)] : [name(first), name(last)];
		}
		const separator = format === "long" ? " to " : "-";
		return [`${name(first)}${separator}${name(last)}`];
	});
	return parts.length < 2
		? parts.join("")
		: `${parts.slice(0, -1).join(", ")} and ${parts.at(-1)}`;
};
