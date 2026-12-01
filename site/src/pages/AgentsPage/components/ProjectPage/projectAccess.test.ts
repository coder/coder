import { describe, expect, it } from "vitest";
import type { ChatProjectACL } from "#/api/typesGenerated";
import {
	MockChatProjectACL,
	MockEveryoneGroup,
	MockGroup,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import {
	buildAccessEntries,
	countAccessEntries,
	formatProjectMembers,
} from "./projectAccess";

describe("formatProjectMembers", () => {
	it.each([
		[1, 0, false, "1 member"],
		[3, 0, false, "3 members"],
		[1, 1, false, "1 member, 1 group"],
		[2, 3, false, "2 members, 3 groups"],
		[1, 1, true, "Everyone, 1 member"],
		[2, 3, true, "Everyone, 2 members, 2 groups"],
	])(
		"formats %i members, %i groups and Everyone %s as %s",
		(memberCount, groupCount, sharedWithEveryone, expected) => {
			expect(
				formatProjectMembers({ memberCount, groupCount, sharedWithEveryone }),
			).toBe(expected);
		},
	);
});

describe("countAccessEntries", () => {
	it("counts the owner as a member and finds the Everyone group", () => {
		const entries = buildAccessEntries({
			...MockChatProjectACL,
			groups: [
				...MockChatProjectACL.groups,
				{ ...MockEveryoneGroup, role: "use" },
			],
		});
		expect(countAccessEntries(entries)).toEqual({
			memberCount: MockChatProjectACL.users.length + 1,
			groupCount: MockChatProjectACL.groups.length + 1,
			sharedWithEveryone: true,
		});
	});
});

describe("buildAccessEntries", () => {
	const mockUnnamedUser = {
		...MockUserMember,
		id: "unnamed-user",
		username: "unnamed",
		name: "",
	};
	const mockACL: ChatProjectACL = {
		...MockChatProjectACL,
		users: [...MockChatProjectACL.users, { ...mockUnnamedUser, role: "use" }],
	};

	it("lists the owner first, then users and groups each sorted by name", () => {
		const mockGroupB = {
			...MockGroup,
			id: "group-b",
			name: "team 10",
			display_name: "",
		};
		const entries = buildAccessEntries({
			...mockACL,
			users: [...mockACL.users].reverse(),
			groups: [
				{ ...mockGroupB, role: "use" },
				{ ...MockGroup, id: "group-a", display_name: "Team 9", role: "use" },
			],
		});
		expect(entries.map(({ kind, id }) => ({ kind, id }))).toEqual([
			{ kind: "owner", id: MockUserOwner.id },
			{ kind: "user", id: MockUserMember.id },
			{ kind: "user", id: mockUnnamedUser.id },
			{ kind: "group", id: "group-a" },
			{ kind: "group", id: mockGroupB.id },
		]);
	});

	it("names users by username when they have no display name", () => {
		const [, , unnamed] = buildAccessEntries(mockACL);
		expect(unnamed).toMatchObject({
			name: mockUnnamedUser.username,
			subtitle: undefined,
		});
	});
});
