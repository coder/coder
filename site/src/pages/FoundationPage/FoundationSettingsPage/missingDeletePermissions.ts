import type { Foundation } from "#/api/typesGenerated";

type DeletePermission = "apply" | "attach";

/** The permissions that deleting the foundation needs and the user lacks. */
export const missingDeletePermissions = (
	foundation: Foundation,
	canApply: boolean,
	canAttach: boolean,
): DeletePermission[] => {
	const missing: DeletePermission[] = [];
	const hasState =
		Boolean(foundation.state_build_id) || foundation.state_may_be_incomplete;
	if (hasState && !canApply) {
		missing.push("apply");
	}
	const hasAttachedTemplates = foundation.templates?.some(
		(template) => template.attached,
	);
	if (hasAttachedTemplates && !canAttach) {
		missing.push("attach");
	}
	return missing;
};
