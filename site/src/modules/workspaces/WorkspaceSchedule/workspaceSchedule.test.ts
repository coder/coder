import {
	DAYS,
	type Day,
	daysSummary,
	formatTimezone,
	startTimeOptions,
	stopAfterOptions,
} from "./workspaceSchedule";

test("startTimeOptions keeps an off-step start time", () => {
	expect(startTimeOptions("16:20")).toContain("16:20");
});

test("stopAfterOptions keeps an off-list value in order", () => {
	expect(stopAfterOptions(36).slice(-2)).toEqual([24, 36]);
});

describe("formatTimezone", () => {
	const winter = new Date("2026-01-15T12:00:00Z");
	it.each<[string, string]>([
		["Europe/Berlin", "Europe/Berlin (UTC +1)"],
		["Asia/Kolkata", "Asia/Kolkata (UTC +5:30)"],
		["UTC", "UTC (UTC +0)"],
		["Not/AZone", "Not/AZone"],
	])("formats %s as %s", (zone, label) => {
		expect(formatTimezone(zone, winter)).toBe(label);
	});
});

describe("daysSummary", () => {
	const pick = (...picked: Day[]): Record<Day, boolean> => ({
		monday: picked.includes("monday"),
		tuesday: picked.includes("tuesday"),
		wednesday: picked.includes("wednesday"),
		thursday: picked.includes("thursday"),
		friday: picked.includes("friday"),
		saturday: picked.includes("saturday"),
		sunday: picked.includes("sunday"),
	});
	const weekdays = pick("monday", "tuesday", "wednesday", "thursday", "friday");

	it.each<[Record<Day, boolean>, "long" | "short", string]>([
		[weekdays, "long", "Monday to Friday"],
		[weekdays, "short", "Mon to Fri"],
		[
			pick("monday", "tuesday", "thursday", "saturday", "sunday"),
			"short",
			"Mon, Tue, Thu, Sat, and Sun",
		],
		[pick("saturday", "sunday"), "short", "Sat and Sun"],
		[pick(...DAYS), "long", "every day"],
	])("summarizes %j in %s form as %s", (days, format, summary) => {
		expect(daysSummary(days, format)).toBe(summary);
	});
});
