import type { Organization } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { TableCell } from "#/components/Table/Table";

/** The Organization cell of a models table row. Nothing renders when the organization is undefined. */
export const OrganizationCell: React.FC<{
	organization: Organization | undefined;
}> = ({ organization }) => {
	if (!organization) {
		return null;
	}
	const organizationName = organization.display_name || organization.name;
	return (
		<TableCell className="min-w-0">
			<AvatarData
				truncate
				title={<span title={organizationName}>{organizationName}</span>}
				avatar={
					<Avatar
						variant="icon"
						src={organization.icon}
						fallback={organizationName}
					/>
				}
			/>
		</TableCell>
	);
};
