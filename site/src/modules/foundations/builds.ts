import type {
	Foundation,
	FoundationBuild,
	FoundationBuildAction,
	FoundationStateDisposition,
	ProvisionerJobStatus,
} from "#/api/typesGenerated";

/** How often foundation pages refetch while a build can still change. */
export const foundationBuildRefetchInterval = 5_000;

const activeJobStatuses: readonly ProvisionerJobStatus[] = [
	"pending",
	"running",
	"canceling",
];

/** Returns true while the build's job has not finished. */
export const isFoundationBuildActive = (build: FoundationBuild): boolean =>
	activeJobStatuses.includes(build.job.status);

/** Display names of the build actions, which the UI capitalizes. */
export const foundationBuildActionLabels: Record<
	FoundationBuildAction,
	string
> = {
	plan: "Plan",
	apply: "Apply",
	destroy: "Destroy",
};

const stateDispositionLabels: Record<FoundationStateDisposition, string> = {
	checkpoint: "Saved",
	unchanged: "Unchanged",
	unknown: "Unknown",
};

/** Describes what the build did, or will do, to the stored Terraform state. */
export const getFoundationBuildStateLabel = (
	build: FoundationBuild,
): string => {
	if (build.state_disposition) {
		return stateDispositionLabels[build.state_disposition];
	}
	if (build.action === "plan") {
		return "Not changed by Plans";
	}
	return isFoundationBuildActive(build) ? "Pending" : "None";
};

/**
 * Returns true when an Apply can reuse the Plan as its reviewed Plan: the Plan
 * succeeded against the state the foundation holds now, and no template was
 * attached or detached since. The server makes the same checks.
 */
export const isPlanApplicable = (
	build: FoundationBuild,
	foundation: Foundation,
): boolean => {
	if (
		build.action !== "plan" ||
		build.job.status !== "succeeded" ||
		build.input_state_build_id !== foundation.state_build_id
	) {
		return false;
	}
	// The foundation lists only templates the user can read, so only those can
	// show that attachments changed.
	const planned = new Set(build.template_ids);
	return foundation.templates.every(
		(template) => template.associated === planned.has(template.id),
	);
};

/**
 * Explains why the one-build-at-a-time fence blocks an Apply or Destroy, or
 * returns undefined when it does not.
 */
const getFenceBlockedReason = (
	foundation: Foundation,
	verb: string,
): string | undefined => {
	if (foundation.status === "needs_reconciliation") {
		return `Reconcile the foundation before you ${verb} it.`;
	}
	if (foundation.active_build_id) {
		return `Another Apply or Destroy is in progress. You can ${verb} once it finishes.`;
	}
	return undefined;
};

/** Explains why an Apply cannot start, or returns undefined when it can. */
export const getApplyBlockedReason = (
	foundation: Foundation,
): string | undefined => {
	const fenceReason = getFenceBlockedReason(foundation, "apply");
	if (fenceReason) {
		return fenceReason;
	}
	if (!foundation.latest_version_id) {
		return "Create a version before you apply.";
	}
	return undefined;
};

/** Explains why a Destroy cannot start, or returns undefined when it can. */
export const getDestroyBlockedReason = (
	foundation: Foundation,
): string | undefined => {
	const fenceReason = getFenceBlockedReason(foundation, "destroy");
	if (fenceReason) {
		return fenceReason;
	}
	// The server's check for state that may still hold resources.
	if (!foundation.state_build_id || foundation.status === "destroyed") {
		return "There is no infrastructure to destroy.";
	}
	return undefined;
};
