import type { UserDefaultWorkspaceSchedule } from "#/api/typesGenerated";
import { scheduleSummary } from "./userWorkspaceSchedule";

describe("scheduleSummary", () => {
	const weekdays9am = "CRON_TZ=UTC 0 9 * * 1-5";
	const eightHours = 8 * 60 * 60 * 1000;

	it.each<[UserDefaultWorkspaceSchedule, string]>([
		[
			{ autostart_schedule: weekdays9am, ttl_ms: eightHours },
			"Starts at 9:00 AM Monday to Friday and stops after 8 hours.",
		],
		[
			{ autostart_schedule: weekdays9am },
			"Starts at 9:00 AM Monday to Friday. Stops after the template default.",
		],
		[
			{ autostart_schedule: "", ttl_ms: eightHours },
			"No autostart defined. Stops 8 hours after you start a workspace.",
		],
		[
			{ autostart_schedule: "" },
			"No schedule set. Each workspace uses its template's default.",
		],
	])("summarizes %j", (schedule, summary) => {
		expect(scheduleSummary(schedule)).toBe(summary);
	});
});
