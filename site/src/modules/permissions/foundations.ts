import type {
	AuthorizationCheck,
	Experiment,
	Foundation,
} from "#/api/typesGenerated";
import type { Permissions } from "#/modules/permissions";

/**
 * Returns true when the foundations experiment is enabled and the user can
 * read foundations in at least one organization.
 */
export const canViewFoundations = (
	experiments: readonly Experiment[],
	permissions: Permissions,
): boolean =>
	experiments.includes("foundations") && permissions.viewAnyFoundation;

/**
 * Checks what the user may do with one foundation, and whether they may list
 * the provisioner daemons that would run its builds.
 */
export const foundationPermissionChecks = (
	foundation: Pick<Foundation, "id" | "organization_id">,
) => {
	const object = {
		resource_type: "foundation",
		resource_id: foundation.id,
		organization_id: foundation.organization_id,
	} as const;
	return {
		updateFoundation: { object, action: "update" },
		applyFoundation: { object, action: "apply" },
		deleteFoundation: { object, action: "delete" },
		// The provisioner daemons endpoint authorizes on provisioner jobs.
		viewProvisionerDaemons: {
			object: {
				resource_type: "provisioner_jobs",
				organization_id: foundation.organization_id,
			},
			action: "read",
		},
	} as const satisfies Record<string, AuthorizationCheck>;
};

export type FoundationPermissions = Record<
	keyof ReturnType<typeof foundationPermissionChecks>,
	boolean
>;

/**
 * Checks `use` on each foundation, keyed by foundation ID. Attaching a template
 * needs `use` on the new foundation, and switching or detaching it also needs
 * `use` on the current one.
 */
export const foundationUsePermissionChecks = (
	foundations: readonly Pick<Foundation, "id" | "organization_id">[],
): Record<string, AuthorizationCheck> =>
	Object.fromEntries(
		foundations.map((foundation) => [
			foundation.id,
			{
				object: {
					resource_type: "foundation",
					resource_id: foundation.id,
					organization_id: foundation.organization_id,
				},
				action: "use",
			},
		]),
	);

/**
 * Checks `apply` on any foundation in an organization, for a foundation that
 * does not exist yet.
 */
export const foundationApplyPermissionChecks = (organizationId: string) =>
	({
		applyFoundation: {
			object: { resource_type: "foundation", organization_id: organizationId },
			action: "apply",
		},
	}) as const satisfies Record<string, AuthorizationCheck>;
