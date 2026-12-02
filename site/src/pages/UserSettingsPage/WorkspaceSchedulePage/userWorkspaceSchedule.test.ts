import { MockWorkspace } from "#/testHelpers/entities";
import { workspaceScheduleLabel } from "./userWorkspaceSchedule";

describe("workspaceScheduleLabel", () => {
	it.each<[string | undefined, number | undefined, string]>([
		["CRON_TZ=UTC 30 9 * * 1-5", 2 * 60 * 60 * 1000, "Starts 9:30 AM, Mon-Fri"],
		[undefined, 60 * 60 * 1000, "Stops after 1 hour"],
		[undefined, undefined, "No schedule"],
	])("describes %s with TTL %s as %s", (autostart_schedule, ttl_ms, label) => {
		expect(
			workspaceScheduleLabel({ ...MockWorkspace, autostart_schedule, ttl_ms }),
		).toBe(label);
	});
});
