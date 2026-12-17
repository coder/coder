import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import type { QueryRead } from "#/modules/foundations/queryRead";
import {
	MockFoundation,
	MockFoundationApplyBuild,
	MockFoundationApplyBuildOfLatestVersion,
	MockFoundationPlanBuild,
	MockFoundationWithoutVersion,
	MockNeverAppliedFoundation,
	MockUnprotectedFoundation,
} from "#/testHelpers/foundations";
import {
	type OverviewBanner,
	outputsState,
	overviewBanners,
	planToReview,
	type UnappliedVersionPlanState,
	unappliedVersionPlanState,
} from "./overview";

describe("overviewBanners", () => {
	const mockDestroyedFoundation: Foundation = {
		...MockNeverAppliedFoundation,
		status: "destroyed",
	};
	const mockFailedFoundation: Foundation = {
		...MockNeverAppliedFoundation,
		status: "failed",
		state_may_be_incomplete: true,
	};
	const mockStateNotStoredFoundation: Foundation = {
		...MockFoundation,
		state_may_be_incomplete: true,
	};
	const mockFoundationInProgress: Foundation = {
		...MockFoundation,
		in_progress_build_id: "test-foundation-build-15",
	};

	type BannerCase = {
		name: string;
		foundation: Foundation;
		appliedBuild?: FoundationBuild;
		expected: OverviewBanner[];
	};

	it.each<BannerCase>([
		{
			name: "nothing for an applied latest version",
			foundation: MockFoundation,
			appliedBuild: MockFoundationApplyBuildOfLatestVersion,
			expected: [],
		},
		{
			name: "a latest version that is not the applied version",
			foundation: MockFoundation,
			appliedBuild: MockFoundationApplyBuild,
			expected: [{ type: "unappliedVersion", reason: "otherVersionApplied" }],
		},
		{
			name: "no unapplied version until the applied build is read",
			foundation: MockFoundation,
			expected: [],
		},
		{
			name: "a version that was never applied",
			foundation: MockNeverAppliedFoundation,
			expected: [{ type: "unappliedVersion", reason: "neverApplied" }],
		},
		{
			name: "no apply in effect after a destroy",
			foundation: mockDestroyedFoundation,
			expected: [{ type: "unappliedVersion", reason: "noApply" }],
		},
		{
			name: "the failure with the state note",
			foundation: mockFailedFoundation,
			expected: [
				{ type: "failed", stateMayBeIncomplete: true },
				{ type: "unappliedVersion", reason: "noApply" },
			],
		},
		{
			name: "a state that is not stored",
			foundation: mockStateNotStoredFoundation,
			appliedBuild: MockFoundationApplyBuildOfLatestVersion,
			expected: [{ type: "stateNotStored" }],
		},
		{
			name: "the build in progress in place of the unapplied version",
			foundation: mockFoundationInProgress,
			appliedBuild: MockFoundationApplyBuild,
			expected: [{ type: "inProgress" }],
		},
		{
			name: "destroy protection off",
			foundation: MockUnprotectedFoundation,
			appliedBuild: MockFoundationApplyBuildOfLatestVersion,
			expected: [{ type: "destroyProtectionOff" }],
		},
		{
			name: "no version",
			foundation: MockFoundationWithoutVersion,
			expected: [{ type: "noVersion" }],
		},
	])("shows $name", ({ foundation, appliedBuild, expected }) => {
		expect(overviewBanners(foundation, appliedBuild)).toEqual(expected);
	});
});

describe("planToReview", () => {
	const mockFailedPlanBuild: FoundationBuild = {
		...MockFoundationPlanBuild,
		id: "test-foundation-build-17",
		build_number: 17,
		job: { ...MockFoundationPlanBuild.job, status: "failed" },
	};
	const mockDestroyPlanBuild: FoundationBuild = {
		...MockFoundationPlanBuild,
		id: "test-foundation-build-16",
		build_number: 16,
		plan_mode: "destroy",
	};
	const mockPlanBuildOfOtherVersion: FoundationBuild = {
		...MockFoundationPlanBuild,
		id: "test-foundation-build-15",
		build_number: 15,
		foundation_version_id: MockFoundationApplyBuild.foundation_version_id,
	};
	const mockOlderPlanBuild: FoundationBuild = {
		...MockFoundationPlanBuild,
		id: "test-foundation-build-13",
		build_number: 13,
	};

	it("picks the newest succeeded normal plan of the latest version", () => {
		expect(
			planToReview(MockFoundation, [
				mockFailedPlanBuild,
				mockDestroyPlanBuild,
				mockPlanBuildOfOtherVersion,
				MockFoundationPlanBuild,
				mockOlderPlanBuild,
			]),
		).toBe(MockFoundationPlanBuild);
	});
});

describe("unappliedVersionPlanState", () => {
	const mockStalePlanBuild: FoundationBuild = {
		...MockFoundationPlanBuild,
		plan_review: { can_apply: false, blocked_reason: "stale", templates: [] },
	};
	const mockError = new Error("Unable to read.");
	const mockBuildsRead = { data: [MockFoundationPlanBuild], error: null };
	const mockPendingRead = { data: undefined, error: null };

	type PlanStateCase = {
		name: string;
		builds: QueryRead<FoundationBuild[]>;
		candidate?: FoundationBuild;
		plan: QueryRead<FoundationBuild>;
		expected: UnappliedVersionPlanState;
	};

	it.each<PlanStateCase>([
		{
			name: "names a plan that can apply",
			builds: mockBuildsRead,
			candidate: MockFoundationPlanBuild,
			plan: { data: MockFoundationPlanBuild, error: null },
			expected: { type: "canApply", plan: MockFoundationPlanBuild },
		},
		{
			name: "says a stale plan is blocked",
			builds: mockBuildsRead,
			candidate: MockFoundationPlanBuild,
			plan: { data: mockStalePlanBuild, error: null },
			expected: { type: "blocked", plan: mockStalePlanBuild },
		},
		{
			name: "gives up on a plan whose read failed",
			builds: mockBuildsRead,
			candidate: MockFoundationPlanBuild,
			plan: { data: undefined, error: mockError },
			expected: { type: "planReadFailed" },
		},
		{
			name: "offers a plan when none was found",
			builds: { data: [], error: null },
			plan: mockPendingRead,
			expected: { type: "noPlan" },
		},
		{
			name: "offers nothing when the builds read failed",
			builds: { data: undefined, error: mockError },
			plan: mockPendingRead,
			expected: { type: "buildsReadFailed" },
		},
		{
			name: "waits for the builds",
			builds: mockPendingRead,
			plan: mockPendingRead,
			expected: { type: "loading" },
		},
	])("$name", ({ builds, candidate, plan, expected }) => {
		expect(unappliedVersionPlanState({ builds, candidate, plan })).toEqual(
			expected,
		);
	});
});

describe("outputsState", () => {
	const mockPendingDestroyBuild: FoundationBuild = {
		...MockFoundationApplyBuild,
		id: "test-foundation-build-15",
		build_number: 15,
		action: "destroy",
		job: {
			...MockFoundationApplyBuild.job,
			status: "pending",
			worker_id: undefined,
		},
	};
	const mockFailedDestroyBuild: FoundationBuild = {
		...mockPendingDestroyBuild,
		job: { ...MockFoundationApplyBuild.job, status: "failed" },
	};
	const mockDestroyingFoundation: Foundation = {
		...MockNeverAppliedFoundation,
		status: "applied",
		in_progress_build_id: mockPendingDestroyBuild.id,
	};
	const mockFailedFoundation: Foundation = {
		...MockNeverAppliedFoundation,
		status: "failed",
	};

	it.each<
		[string, Foundation, FoundationBuild[], ReturnType<typeof outputsState>]
	>([
		["published", MockFoundation, [], { type: "published" }],
		[
			"withdrawn by a destroy in progress",
			mockDestroyingFoundation,
			[mockPendingDestroyBuild, MockFoundationApplyBuild],
			{ type: "withdrawn", destroy: mockPendingDestroyBuild },
		],
		[
			"withdrawn by a destroy a provisioner picked up",
			mockFailedFoundation,
			[mockFailedDestroyBuild, MockFoundationApplyBuild],
			{ type: "withdrawn", destroy: mockFailedDestroyBuild },
		],
		[
			"no apply in effect",
			MockNeverAppliedFoundation,
			[MockFoundationPlanBuild],
			{ type: "noApply" },
		],
	])("is %s", (_, foundation, builds, expected) => {
		expect(outputsState(foundation, builds)).toEqual(expected);
	});
});
