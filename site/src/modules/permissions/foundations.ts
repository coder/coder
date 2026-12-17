import type { AuthorizationCheck } from "#/api/typesGenerated";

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
