import type { Organization } from "#/api/typesGenerated";
import type { OrganizationPermissions } from "#/modules/permissions/organizations";

/** Returns the organizations whose MCP event settings the user can change. */
export const manageableMCPEventsOrganizations = (
	organizations: readonly Organization[],
	permissionsByOrganization:
		| Readonly<Record<string, OrganizationPermissions | undefined>>
		| undefined,
): readonly Organization[] =>
	organizations.filter(
		(organization) =>
			permissionsByOrganization?.[organization.id]?.editSettings,
	);
