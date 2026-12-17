import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import {
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationPlanBuild,
	MockFoundationRunningApplyBuild,
} from "#/testHelpers/foundations";
import {
	failureStanding,
	type ResultStanding,
	resultStanding,
} from "./applyResult";

const mockOlderApply: FoundationBuild = {
	...MockFoundationApplyBuild,
	id: "test-foundation-build-10",
	build_number: 10,
};
const mockFailedFoundation: Foundation = {
	...MockFoundation,
	status: "failed",
	applied_build_id: undefined,
};

describe("resultStanding", () => {
	it.each<
		[
			string,
			Foundation,
			FoundationBuild,
			FoundationBuild[] | undefined,
			ResultStanding,
		]
	>([
		[
			"the applied build, without the builds",
			MockFoundation,
			MockFoundationApplyBuild,
			undefined,
			"current",
		],
		[
			"the newest finished apply, past a running one and a plan",
			mockFailedFoundation,
			MockFoundationApplyBuild,
			[
				MockFoundationRunningApplyBuild,
				MockFoundationPlanBuild,
				MockFoundationApplyBuild,
			],
			"current",
		],
		[
			"an apply with a newer finished one",
			mockFailedFoundation,
			mockOlderApply,
			[MockFoundationApplyBuild, mockOlderApply],
			"superseded",
		],
		[
			"an apply while the builds are not read",
			mockFailedFoundation,
			MockFoundationApplyBuild,
			undefined,
			"unknown",
		],
		[
			"an apply past a newer one that ended before a provisioner took it",
			mockFailedFoundation,
			mockOlderApply,
			[
				{
					...MockFoundationApplyBuild,
					job: {
						...MockFoundationApplyBuild.job,
						status: "canceled",
						worker_id: undefined,
					},
				},
				mockOlderApply,
			],
			"current",
		],
		[
			"an apply while a newer destroy waits",
			{ ...MockFoundation, applied_build_id: undefined },
			MockFoundationApplyBuild,
			[
				{
					...MockFoundationRunningApplyBuild,
					action: "destroy",
					job: {
						...MockFoundationRunningApplyBuild.job,
						status: "pending",
						worker_id: undefined,
					},
				},
				MockFoundationApplyBuild,
			],
			"unknown",
		],
	])("holds for %s", (_, foundation, build, builds, expected) => {
		expect(resultStanding(foundation, build, builds)).toBe(expected);
	});
});

describe("failureStanding", () => {
	it.each<[string, Foundation, FoundationBuild[] | undefined, ResultStanding]>([
		["a foundation that has not failed", MockFoundation, [], "superseded"],
		[
			"no newer finished apply or destroy",
			mockFailedFoundation,
			[mockOlderApply],
			"current",
		],
		[
			"a newer finished apply a provisioner took",
			mockFailedFoundation,
			[MockFoundationApplyBuild, mockOlderApply],
			"superseded",
		],
		[
			"a newer apply that ended before a provisioner took it",
			mockFailedFoundation,
			[
				{
					...MockFoundationApplyBuild,
					job: {
						...MockFoundationApplyBuild.job,
						status: "canceled",
						worker_id: undefined,
					},
				},
				mockOlderApply,
			],
			"current",
		],
		[
			"unknown while the builds are not read",
			mockFailedFoundation,
			undefined,
			"unknown",
		],
	])("holds for %s", (_, foundation, builds, expected) => {
		expect(failureStanding(foundation, mockOlderApply, builds)).toBe(expected);
	});
});
