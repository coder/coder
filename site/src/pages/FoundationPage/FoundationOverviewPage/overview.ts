import type { Foundation, FoundationBuild } from "#/api/typesGenerated";
import {
	hasUnappliedVersion,
	latestFoundationVersionId,
} from "#/modules/foundations/foundationVersions";
import type { QueryRead } from "#/modules/foundations/queryRead";

/** Why the unapplied version banner shows. */
export type UnappliedVersionReason =
	| "otherVersionApplied"
	| "neverApplied"
	| "noApply";

/** A banner at the top of the Overview. */
export type OverviewBanner =
	| { type: "failed"; stateMayBeIncomplete: boolean }
	| { type: "stateNotStored" }
	| { type: "inProgress" }
	| { type: "unappliedVersion"; reason: UnappliedVersionReason }
	| { type: "destroyProtectionOff" }
	| { type: "noVersion" };

/** The banners at the top of the Overview, in the order they show. */
export const overviewBanners = (
	foundation: Foundation,
	appliedBuild: FoundationBuild | undefined,
): OverviewBanner[] => {
	const banners: OverviewBanner[] = [];

	if (foundation.status === "failed") {
		banners.push({
			type: "failed",
			stateMayBeIncomplete: foundation.state_may_be_incomplete,
		});
	} else if (foundation.state_may_be_incomplete) {
		banners.push({ type: "stateNotStored" });
	}

	const hasVersion = latestFoundationVersionId(foundation) !== undefined;
	if (foundation.in_progress_build_id) {
		banners.push({ type: "inProgress" });
	} else if (hasVersion) {
		const reason = unappliedVersionReason(foundation, appliedBuild);
		if (reason) {
			banners.push({ type: "unappliedVersion", reason });
		}
	}

	if (!foundation.prevent_destroy_with_workspaces) {
		banners.push({ type: "destroyProtectionOff" });
	}
	if (!hasVersion) {
		banners.push({ type: "noVersion" });
	}

	return banners;
};

const unappliedVersionReason = (
	foundation: Foundation,
	appliedBuild: FoundationBuild | undefined,
): UnappliedVersionReason | undefined => {
	if (foundation.applied_build_id) {
		if (!appliedBuild || !hasUnappliedVersion(foundation, appliedBuild)) {
			return undefined;
		}
		return "otherVersionApplied";
	}
	return foundation.status === "never_applied" ? "neverApplied" : "noApply";
};

/**
 * Chooses the plan that the unapplied version banner names: the newest
 * succeeded normal plan of the latest version.
 *
 * @param builds The first page of the foundation's builds, newest first
 */
export const planToReview = (
	foundation: Foundation,
	builds: readonly FoundationBuild[],
): FoundationBuild | undefined => {
	const latestVersionId = latestFoundationVersionId(foundation);
	return builds.find(
		(build) =>
			build.action === "plan" &&
			build.plan_mode === "normal" &&
			build.foundation_version_id === latestVersionId &&
			build.job.status === "succeeded",
	);
};

/** What the unapplied version banner says about its plan. */
export type UnappliedVersionPlanState =
	| { type: "loading" }
	| { type: "canApply"; plan: FoundationBuild }
	| { type: "blocked"; plan: FoundationBuild }
	| { type: "planReadFailed" }
	| { type: "noPlan" }
	| { type: "buildsReadFailed" };

type UnappliedVersionPlanInput = {
	/** The read of the first page of the foundation's builds. */
	builds: QueryRead<FoundationBuild[]>;
	/** The plan that `planToReview` chose from those builds. */
	candidate: FoundationBuild | undefined;
	/** The single read of the candidate, which carries its review. */
	plan: QueryRead<FoundationBuild>;
};

/**
 * Decides what the unapplied version banner says about its plan. The plan is
 * named as one to apply only when its review says it can apply.
 */
export const unappliedVersionPlanState = ({
	builds,
	candidate,
	plan,
}: UnappliedVersionPlanInput): UnappliedVersionPlanState => {
	if (!builds.data) {
		return builds.error ? { type: "buildsReadFailed" } : { type: "loading" };
	}
	if (!candidate) {
		return { type: "noPlan" };
	}
	if (plan.data) {
		return plan.data.plan_review?.can_apply
			? { type: "canApply", plan: plan.data }
			: { type: "blocked", plan: plan.data };
	}
	return plan.error ? { type: "planReadFailed" } : { type: "loading" };
};

type OutputsState =
	| { type: "published" }
	| { type: "withdrawn"; destroy: FoundationBuild }
	| { type: "noApply" };

/**
 * Whether the foundation publishes outputs, and why not when it does not.
 *
 * @param builds The first page of the foundation's builds, newest first
 */
export const outputsState = (
	foundation: Foundation,
	builds: readonly FoundationBuild[],
): OutputsState => {
	if (foundation.applied_build_id) {
		return { type: "published" };
	}
	for (const build of builds) {
		if (build.action === "apply" && build.job.status === "succeeded") {
			break;
		}
		if (
			build.action === "destroy" &&
			(build.job.worker_id || build.id === foundation.in_progress_build_id)
		) {
			return { type: "withdrawn", destroy: build };
		}
	}
	return { type: "noApply" };
};
