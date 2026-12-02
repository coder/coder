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
