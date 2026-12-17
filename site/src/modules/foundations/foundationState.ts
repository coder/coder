import type { Foundation } from "#/api/typesGenerated";
import type { FoundationPermissions } from "#/modules/permissions/foundations";

/**
 * Whether the foundation's state is not stored, so that no Plan can run until
 * a state is pushed.
 */
const isFoundationStateNotStored = (foundation: Foundation): boolean =>
	foundation.state_may_be_incomplete && foundation.status !== "failed";

/**
 * Whether the user can start a Plan of the foundation: they may update it and
 * its state is stored.
 */
export const canStartFoundationPlan = (
	foundation: Foundation,
	permissions: FoundationPermissions,
): boolean =>
	permissions.canUpdateFoundation && !isFoundationStateNotStored(foundation);

/**
 * Whether the user can start a destroy Plan of the foundation: they can start
 * a Plan and the foundation has a state.
 */
export const canStartFoundationDestroyPlan = (
	foundation: Foundation,
	permissions: FoundationPermissions,
): boolean =>
	canStartFoundationPlan(foundation, permissions) &&
	Boolean(foundation.state_build_id);
