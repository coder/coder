import type { AuthorizationCheck, Experiment } from "#/api/typesGenerated";
import type { Permissions } from "#/modules/permissions";

/** Checks on the foundations of an organization. */
export const foundationPermissionChecks = (organizationId: string) =>
	({
		canUpdateFoundation: {
			object: { resource_type: "foundation", organization_id: organizationId },
			action: "update",
		},
		canApplyFoundation: {
			object: { resource_type: "foundation", organization_id: organizationId },
			action: "apply",
		},
		canDeleteFoundation: {
			object: { resource_type: "foundation", organization_id: organizationId },
			action: "delete",
		},
		canAttachFoundation: {
			object: { resource_type: "foundation", organization_id: organizationId },
			action: "attach",
		},
	}) satisfies Record<string, AuthorizationCheck>;

/** Authorization results for checks on the foundations of an organization. */
export type FoundationPermissions = Record<
	keyof ReturnType<typeof foundationPermissionChecks>,
	boolean
>;

/** Whether the foundations experiment is on. */
export const isFoundationsExperimentOn = (
	experiments: readonly Experiment[],
): boolean => experiments.includes("foundations");

/**
 * Whether the user sees the Foundations pages: the foundations experiment is
 * on and the user can read foundations in some organization.
 */
export const canViewFoundations = (
	experiments: readonly Experiment[],
	permissions: Permissions,
): boolean => {
	return (
		isFoundationsExperimentOn(experiments) && permissions.viewAnyFoundation
	);
};
