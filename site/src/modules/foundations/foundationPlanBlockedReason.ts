import type { FoundationPlanBlockedReason } from "#/api/typesGenerated";

/** Says why a plan cannot be applied, such as "A new plan is needed." */
export const foundationPlanBlockedReasonText = (
	reason: FoundationPlanBlockedReason,
): string => {
	switch (reason) {
		case "stale":
			return "A new plan is needed.";
		case "build_in_progress":
			return "An apply or destroy has not finished.";
		case "destroy_protection":
			return "Destroy protection is on and workspaces depend on this foundation.";
		case "too_large":
			return "The build is too large for a provisioner.";
	}
};
