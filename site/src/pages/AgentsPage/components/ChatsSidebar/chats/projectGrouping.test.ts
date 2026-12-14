import { describe, expect, it } from "vitest";
import type { Chat } from "#/api/typesGenerated";
import { MockChat } from "#/testHelpers/chatEntities";
import {
	MockChatProject,
	MockChatProjectSummary,
	MockDefaultOrganization,
	MockOrganization2,
	MockUserMember,
	MockUserOwner,
} from "#/testHelpers/entities";
import {
	countProjectFolderPins,
	getOrganizationLabels,
	groupChatsByProject,
	mergeProjectFolderChats,
} from "./projectGrouping";

describe("groupChatsByProject", () => {
	it("files chats under a pinned project and leaves the rest unfiled", () => {
		const mockLooseChat = { ...MockChat, id: "loose" };
		const mockFiledChat = {
			...MockChat,
			id: "filed",
			organization_id: MockChatProject.organization_id,
			project_id: MockChatProject.id,
		};
		const mockUnloadedProjectChat = {
			...MockChat,
			id: "unloaded",
			project_id: "unloaded-project",
		};

		const grouped = groupChatsByProject(
			[mockLooseChat, mockFiledChat, mockUnloadedProjectChat],
			[MockChatProjectSummary],
			MockUserOwner.id,
		);

		expect(grouped.chatsByProjectId.get(MockChatProject.id)).toEqual([
			mockFiledChat,
		]);
		expect(grouped.unfiledChats).toEqual([
			mockLooseChat,
			mockUnloadedProjectChat,
		]);
	});

	// The summaries can drop a pin before the chat list refetches without the
	// project's chats.
	it("holds back the chats of a known unpinned project", () => {
		const mockUnpinnedChat = {
			...MockChat,
			id: "unpinned",
			project_id: MockChatProject.id,
			pin_order: 0,
		};

		const grouped = groupChatsByProject(
			[mockUnpinnedChat],
			[{ ...MockChatProjectSummary, pinned: false, pin_order: 0 }],
			MockUserOwner.id,
		);

		expect(grouped.chatsByProjectId.size).toBe(0);
		expect(grouped.unfiledChats).toEqual([]);
	});

	it("files a shared chat under a pinned project and leaves it unfiled otherwise", () => {
		const mockOtherProject = { ...MockChatProject, id: "other-project" };
		const mockSharedChat = {
			...MockChat,
			owner_id: MockUserMember.id,
			pin_order: 0,
		};
		const mockFiledSharedChat = {
			...mockSharedChat,
			id: "filed-shared",
			project_id: MockChatProject.id,
		};
		const mockUnpinnedProjectSharedChat = {
			...mockSharedChat,
			id: "unpinned-project-shared",
			project_id: mockOtherProject.id,
		};

		const grouped = groupChatsByProject(
			[mockFiledSharedChat, mockUnpinnedProjectSharedChat],
			[
				MockChatProjectSummary,
				{
					...MockChatProjectSummary,
					project_id: mockOtherProject.id,
					pinned: false,
					pin_order: 0,
				},
			],
			MockUserOwner.id,
		);

		expect(grouped.chatsByProjectId.get(MockChatProject.id)).toEqual([
			mockFiledSharedChat,
		]);
		expect(grouped.unfiledChats).toEqual([mockUnpinnedProjectSharedChat]);
	});

	it("leaves every chat unfiled when no projects are loaded", () => {
		const mockFiledChat = {
			...MockChat,
			id: "filed",
			organization_id: MockChatProject.organization_id,
			project_id: MockChatProject.id,
		};

		const grouped = groupChatsByProject([mockFiledChat], [], MockUserOwner.id);

		expect(grouped.chatsByProjectId.size).toBe(0);
		expect(grouped.unfiledChats).toEqual([mockFiledChat]);
	});
});

describe("mergeProjectFolderChats", () => {
	const mockFolderChat: Chat = {
		...MockChat,
		id: "folder-chat",
		title: "Folder chat",
		owner_id: MockUserOwner.id,
		project_id: MockChatProject.id,
		pin_order: 0,
		archived: false,
		turn_started_at: "2026-10-02T00:00:00Z",
	};
	const mockOlderChat: Chat = {
		...mockFolderChat,
		id: "older-chat",
		title: "Older chat",
		turn_started_at: "2026-10-01T00:00:00Z",
	};
	const mockNewerChat: Chat = {
		...mockFolderChat,
		id: "newer-chat",
		title: "Newer chat",
		turn_started_at: "2026-10-03T00:00:00Z",
	};
	const merge = (
		filedChats: Chat[],
		fetchedChats: Chat[],
		sidebarChats: Chat[] = filedChats,
	) =>
		mergeProjectFolderChats({
			projectId: MockChatProject.id,
			filedChats,
			fetchedChats,
			sidebarChatById: new Map(sidebarChats.map((chat) => [chat.id, chat])),
			currentUserId: MockUserOwner.id,
			archived: false,
		}).map((chat) => chat.title);

	it("adds fetched chats the sidebar has not loaded, newest first", () => {
		expect(merge([mockFolderChat], [mockOlderChat, mockNewerChat])).toEqual([
			"Newer chat",
			"Folder chat",
			"Older chat",
		]);
	});

	it("keeps the filed copy of a chat that both lists hold", () => {
		const mockStaleFetchedChat = { ...mockFolderChat, title: "Stale title" };

		expect(merge([mockFolderChat], [mockStaleFetchedChat])).toEqual([
			"Folder chat",
		]);
	});

	it("drops a stale fetched copy of a chat the sidebar lists elsewhere", () => {
		const mockPinnedInSidebar = { ...mockFolderChat, pin_order: 1 };

		expect(merge([], [mockFolderChat], [mockPinnedInSidebar])).toEqual([]);
	});

	it("drops fetched chats that no longer belong in the folder", () => {
		const mockPinnedChat = { ...mockFolderChat, pin_order: 1 };
		const mockMovedChat = { ...mockFolderChat, project_id: "other-project" };
		const mockArchivedChat = { ...mockFolderChat, archived: true };

		expect(
			merge([], [mockPinnedChat, mockMovedChat, mockArchivedChat]),
		).toEqual([]);
	});

	it("adds a fetched shared chat even when its owner pinned it", () => {
		const mockSharedChat = {
			...mockFolderChat,
			owner_id: MockUserMember.id,
			pin_order: 1,
		};

		expect(merge([], [mockSharedChat])).toEqual(["Folder chat"]);
	});
});

describe("countProjectFolderPins", () => {
	const mockPinnedChat: Chat = {
		...MockChat,
		id: "pinned-chat",
		owner_id: MockUserOwner.id,
		project_id: MockChatProject.id,
		pin_order: 1,
	};
	const mockUnloadedPinnedChat: Chat = {
		...mockPinnedChat,
		id: "unloaded-pinned-chat",
		pin_order: 51,
	};

	it("counts pins only the folder fetched, once each", () => {
		expect(
			countProjectFolderPins({
				projectId: MockChatProject.id,
				filedPinnedChats: [mockPinnedChat],
				sidebarChatById: new Map([
					[mockPinnedChat.id, mockPinnedChat],
					[
						"unpinned-in-sidebar",
						{ ...mockPinnedChat, id: "unpinned-in-sidebar", pin_order: 0 },
					],
				]),
				fetchedChats: [
					mockPinnedChat,
					mockUnloadedPinnedChat,
					{ ...mockPinnedChat, id: "unpinned-in-sidebar" },
					{ ...mockPinnedChat, id: "unpinned-chat", pin_order: 0 },
					{ ...mockPinnedChat, id: "shared-chat", owner_id: MockUserMember.id },
				],
				currentUserId: MockUserOwner.id,
			}),
		).toBe(2);
	});
});

describe("getOrganizationLabels", () => {
	const organizations = [MockDefaultOrganization, MockOrganization2];

	it("labels projects whose name is used in another organization", () => {
		const mockOtherProject = {
			...MockChatProject,
			id: "other",
			name: MockChatProject.name.toUpperCase(),
			organization_id: MockOrganization2.id,
		};

		const labels = getOrganizationLabels(
			[MockChatProject, mockOtherProject],
			organizations,
		);

		expect(labels.get(MockChatProject.id)).toBe(
			MockDefaultOrganization.display_name,
		);
		expect(labels.get(mockOtherProject.id)).toBe(
			MockOrganization2.display_name,
		);
	});

	it("leaves unique names and same-organization duplicates unlabeled", () => {
		const mockSameOrganizationProject = { ...MockChatProject, id: "same" };
		const mockUniqueProject = {
			...MockChatProject,
			id: "unique",
			name: "Unique",
			organization_id: MockOrganization2.id,
		};

		const labels = getOrganizationLabels(
			[MockChatProject, mockSameOrganizationProject, mockUniqueProject],
			organizations,
		);

		expect(labels.size).toBe(0);
	});
});
