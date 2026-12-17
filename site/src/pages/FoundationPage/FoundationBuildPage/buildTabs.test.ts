import {
	MockFoundationApplyBuild,
	MockFoundationPlanBuild,
	MockFoundationRunningPlanBuild,
} from "#/testHelpers/foundations";
import { selectedFoundationBuildTab } from "./buildTabs";

describe("selectedFoundationBuildTab", () => {
	it("keeps the tab the user picked", () => {
		expect(
			selectedFoundationBuildTab(MockFoundationRunningPlanBuild, "files"),
		).toBe("files");
	});

	it.each([
		[
			"a running plan with a summary",
			{
				...MockFoundationPlanBuild,
				job: { ...MockFoundationPlanBuild.job, status: "running" as const },
			},
			"logs",
		],
		["a plan with a summary", MockFoundationPlanBuild, "changes"],
		[
			"a failed plan without a summary",
			{ ...MockFoundationPlanBuild, plan_summary: undefined },
			"logs",
		],
		["an apply", MockFoundationApplyBuild, "logs"],
	])("opens %s on its default tab", (_, build, expected) => {
		expect(selectedFoundationBuildTab(build, null)).toBe(expected);
	});

	it("ignores a tab the build does not have", () => {
		expect(selectedFoundationBuildTab(MockFoundationApplyBuild, "files")).toBe(
			"logs",
		);
	});
});
