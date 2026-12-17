import type { FoundationBuild } from "#/api/typesGenerated";
import {
	MockFoundationApplyBuild,
	MockFoundationPlanBuild,
} from "#/testHelpers/foundations";
import { foundationBuildName } from "./foundationBuildName";

describe("foundationBuildName", () => {
	it.each<[string, FoundationBuild]>([
		["Plan #14", MockFoundationPlanBuild],
		["Destroy plan #14", { ...MockFoundationPlanBuild, plan_mode: "destroy" }],
		["State push #14", { ...MockFoundationPlanBuild, has_state: true }],
		["Apply #12", MockFoundationApplyBuild],
		["Destroy #12", { ...MockFoundationApplyBuild, action: "destroy" }],
	])("names %s", (expected, build) => {
		expect(foundationBuildName(build)).toBe(expected);
	});
});
