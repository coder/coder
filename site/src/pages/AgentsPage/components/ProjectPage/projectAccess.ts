import type {
	ChatProjectACL,
	ChatProjectRole,
	MinimalUser,
} from "#/api/typesGenerated";
import { getGroupSubtitle, isEveryoneGroup } from "#/modules/groups";

type ProjectAccessEntryBase = {
	readonly id: string;
	readonly name: string;
	readonly subtitle: string | undefined;
	readonly avatarUrl: string | undefined;
};

/**
 * Flattens the ACL owner, users, and groups into one list for display. The owner
 * has no role because the ACL never lists them and they can always manage access.
 */
export type ProjectAccessEntry =
	| (ProjectAccessEntryBase & { readonly kind: "owner" })
	| (ProjectAccessEntryBase & {
			readonly kind: "user";
			readonly role: ChatProjectRole;
	  })
	| (ProjectAccessEntryBase & {
			readonly kind: "group";
			readonly role: ChatProjectRole;
			/** The organization's Everyone group, which reaches every member. */
			readonly isEveryone: boolean;
	  });

/** A user or group that can be granted a project role. */
export type ProjectAccessPrincipal = {
	readonly kind: "user" | "group";
	readonly id: string;
};

/** Run once an access change saves, and once it finishes either way. */
export type AccessChangeCallbacks = {
	readonly onSuccess?: () => void;
	readonly onSettled?: () => void;
};

/**
 * Who a project is shared with, as its ACL lists them. A `ChatProject` carries
 * the same counts in `member_count`, `group_count` and `shared_with_everyone`.
 */
export type ProjectAccessCounts = {
	/** The owner plus the users the project is shared with directly. */
	readonly memberCount: number;
	/** Includes the Everyone group. */
	readonly groupCount: number;
	readonly sharedWithEveryone: boolean;
};

/** Counts the entries `buildAccessEntries` returns. */
export const countAccessEntries = (
	entries: readonly ProjectAccessEntry[],
): ProjectAccessCounts => {
	const groups = entries.filter((entry) => entry.kind === "group");
	return {
		memberCount: entries.length - groups.length,
		groupCount: groups.length,
		sharedWithEveryone: groups.some((group) => group.isEveryone),
	};
};

/**
 * Describes who a project is shared with, such as "2 members, 1 group". The
 * Everyone group is named first instead of counted, because it reaches the
 * whole organization.
 */
export const formatProjectMembers = ({
	memberCount,
	groupCount,
	sharedWithEveryone,
}: ProjectAccessCounts): string => {
	const parts = [memberCount === 1 ? "1 member" : `${memberCount} members`];
	if (sharedWithEveryone) {
		parts.unshift("Everyone");
	}
	const otherGroups = sharedWithEveryone ? groupCount - 1 : groupCount;
	if (otherGroups > 0) {
		parts.push(otherGroups === 1 ? "1 group" : `${otherGroups} groups`);
	}
	return parts.join(", ");
};

const userSubtitle = (user: MinimalUser) =>
	user.name ? user.username : undefined;

// The ACL API returns entries in no stable order, so sort them to keep the
// avatar row and dialog from reshuffling between loads.
const compareEntries = (a: ProjectAccessEntry, b: ProjectAccessEntry) =>
	a.name.localeCompare(b.name, undefined, {
		sensitivity: "base",
		numeric: true,
	}) || a.id.localeCompare(b.id);

/**
 * Orders the owner first, then users, then groups, each sorted by name. The
 * ACL never lists the owner in `users`.
 */
export const buildAccessEntries = (
	acl: ChatProjectACL,
): ProjectAccessEntry[] => [
	{
		kind: "owner",
		id: acl.owner.id,
		name: acl.owner.name || acl.owner.username,
		subtitle: userSubtitle(acl.owner),
		avatarUrl: acl.owner.avatar_url,
	},
	...acl.users
		.map(
			(user): ProjectAccessEntry => ({
				kind: "user",
				id: user.id,
				name: user.name || user.username,
				subtitle: userSubtitle(user),
				avatarUrl: user.avatar_url,
				role: user.role,
			}),
		)
		.sort(compareEntries),
	...acl.groups
		.map(
			(group): ProjectAccessEntry => ({
				kind: "group",
				id: group.id,
				name: group.display_name || group.name,
				subtitle: getGroupSubtitle(group),
				avatarUrl: group.avatar_url,
				role: group.role,
				isEveryone: isEveryoneGroup(group),
			}),
		)
		.sort(compareEntries),
];
