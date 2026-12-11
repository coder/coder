import { EllipsisVerticalIcon } from "lucide-react";
import { Link } from "react-router";
import type {
	Group,
	OrganizationMemberWithUserData,
} from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { PremiumBadge } from "#/components/Badge/PresetBadges";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableLoader } from "#/components/TableLoader/TableLoader";
import { useSkipLinkTarget } from "#/modules/dashboard/SkipLinkTarget";
import { UserGroupsCell } from "#/modules/users/UserGroupsCell";
import {
	GroupsHelpPopover,
	RolesHelpPopover,
} from "#/modules/users/UserHelpPopovers";
import { UserRoleCell } from "#/modules/users/UserRoleCell";

export type OrganizationMembersTableProps = {
	// State
	organizationName: string;
	members: Array<OrganizationMemberTableEntry> | undefined;

	// Actions
	onEditMemberRoles: (member: OrganizationMemberWithUserData) => void;
	isUpdatingMemberRoles: boolean;
	removeMember: (member: OrganizationMemberWithUserData) => void;

	// Permissions
	/**
	 * Used to disable the UI of actions that users cannot perform on themselves,
	 * like delete.
	 */
	me: string;
	canEditMembers: boolean;
	canViewActivity: boolean;
};

type OrganizationMemberTableEntry = OrganizationMemberWithUserData & {
	groups: readonly Group[] | undefined;
};

export const OrganizationMembersTable: React.FC<
	OrganizationMembersTableProps
> = (props) => {
	const skipLinkTargetRef = useSkipLinkTarget();
	return (
		<Table
			aria-label="Members"
			ref={skipLinkTargetRef}
			tabIndex={-1}
			className="focus:outline-hidden"
		>
			<TableHeader>
				<TableRow>
					<TableHead className="w-max">User</TableHead>
					<TableHead className="w-1/6">
						<div className="flex items-center gap-2">
							<span>Roles</span>
							<RolesHelpPopover />
						</div>
					</TableHead>
					<TableHead className="w-1/6">
						<div className="flex items-center gap-2">
							<span>Groups</span>
							<GroupsHelpPopover />
						</div>
					</TableHead>
				</TableRow>
			</TableHeader>
			<TableBody>
				<OrganizationMembersTableBody {...props} />
			</TableBody>
		</Table>
	);
};

const OrganizationMembersTableBody: React.FC<OrganizationMembersTableProps> = ({
	organizationName,
	members,

	isUpdatingMemberRoles,
	removeMember,
	onEditMemberRoles,

	me,
	canEditMembers,
	canViewActivity,
}) => {
	if (!members) {
		return <TableLoader />;
	}

	if (!members.length) {
		return <TableEmpty message="No members in this organization" />;
	}

	return (
		<>
			{members.map((member) => (
				<TableRow key={member.user_id} className="align-baseline">
					<TableCell>
						<AvatarData
							avatar={
								<Avatar
									fallback={member.username}
									src={member.avatar_url}
									size="lg"
								/>
							}
							title={member.name || member.username}
							subtitle={member.email}
						/>
					</TableCell>
					<UserRoleCell
						globalRoles={member.global_roles}
						roles={member.roles}
					/>
					<UserGroupsCell userGroups={member.groups} />
					<TableCell className="w-px whitespace-nowrap text-right">
						<div className="flex justify-end">
							{member.user_id !== me && canEditMembers && (
								<DropdownMenu>
									<DropdownMenuTrigger asChild>
										<Button
											size="icon-lg"
											variant="subtle"
											aria-label={`Open menu for ${member.name || member.username}`}
										>
											<EllipsisVerticalIcon aria-hidden="true" />
										</Button>
									</DropdownMenuTrigger>
									<DropdownMenuContent align="end">
										<DropdownMenuItem asChild>
											<Link
												to={`/workspaces?filter=${encodeURIComponent(`owner:${member.username} organization:${organizationName}`)}`}
											>
												View workspaces
											</Link>
										</DropdownMenuItem>

										{canViewActivity && (
											<DropdownMenuItem asChild disabled={!canViewActivity}>
												<Link
													to={`/audit?filter=${encodeURIComponent(`username:${member.username} organization:${organizationName}`)}`}
												>
													View activity {!canViewActivity && <PremiumBadge />}
												</Link>
											</DropdownMenuItem>
										)}

										<DropdownMenuItem
											disabled={isUpdatingMemberRoles}
											onClick={() => onEditMemberRoles(member)}
										>
											Edit roles
										</DropdownMenuItem>

										<DropdownMenuSeparator />

										<DropdownMenuItem
											className="text-content-destructive focus:text-content-destructive"
											onClick={() => removeMember(member)}
										>
											Remove&hellip;
										</DropdownMenuItem>
									</DropdownMenuContent>
								</DropdownMenu>
							)}
						</div>
					</TableCell>
				</TableRow>
			))}
		</>
	);
};
