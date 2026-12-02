import { allowedDaysPhrase, startTimeOptions } from "./workspaceSchedule";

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
