import {
	allowedDaysPhrase,
	DAYS,
	type Day,
	daysSummary,
	startTimeOptions,
} from "./workspaceSchedule";

describe("allowedDaysPhrase", () => {
	it.each<[string[], string]>([
		[["monday", "tuesday", "wednesday", "thursday", "friday"], "weekdays"],
		[["friday", "monday", "wednesday"], "Monday, Wednesday and Friday"],
		[["sunday"], "Sunday"],
	])("describes %j as %s", (days, phrase) => {
		expect(allowedDaysPhrase(days)).toBe(phrase);
	});
});

test("startTimeOptions keeps an off-step start time", () => {
	expect(startTimeOptions("16:20")).toContain("16:20");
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

	it.each<[Record<Day, boolean>, "long" | "short", string]>([
		[
			pick("monday", "tuesday", "wednesday", "thursday", "friday"),
			"long",
			"Monday to Friday",
		],
		[
			pick("monday", "tuesday", "wednesday", "thursday", "friday"),
			"short",
			"Mon-Fri",
		],
		[
			pick("monday", "tuesday", "thursday", "saturday", "sunday"),
			"short",
			"Mon, Tue, Thu, Sat and Sun",
		],
		[pick(...DAYS.map(([day]) => day)), "long", "every day"],
	])("summarizes %j in %s form as %s", (days, format, summary) => {
		expect(daysSummary(days, format)).toBe(summary);
	});
});
