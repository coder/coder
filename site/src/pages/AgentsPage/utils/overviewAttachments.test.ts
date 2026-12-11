import type { Chat } from "#/api/typesGenerated";
import { MockChat } from "#/testHelpers/chatEntities";
import type { MessageAttachment } from "../components/ChatConversation/messageHelpers";
import {
	filterOverviewAttachments,
	getOverviewAttachments,
	type OverviewAttachment,
	type OverviewAttachmentFilter,
} from "./overviewAttachments";

const mockChat: Chat = {
	...MockChat,
	owner_id: "owner",
	owner_name: "Alex Rivera",
	owner_username: "alex",
};

const mockUpload: MessageAttachment = {
	key: "3:0",
	role: "user",
	file: { type: "file", media_type: "text/plain", file_id: "file" },
	href: "/api/v2/chats/files/file",
};

const mockInlineUpload: MessageAttachment = {
	...mockUpload,
	key: "2:0",
	file: { type: "file", media_type: "text/plain", data: "aGk=" },
};

const mockEvictedUpload: MessageAttachment = {
	...mockUpload,
	key: "1:0",
	file: { type: "file", media_type: "text/plain", file_id: "evicted" },
};

describe("getOverviewAttachments", () => {
	it.each<{
		name: string;
		attachment: MessageAttachment;
		chat?: Chat;
		viewerId: string;
		source: string;
		authorName?: string;
	}>([
		{
			name: "the agent's file, even with an author",
			attachment: { ...mockUpload, role: "assistant", createdBy: "owner" },
			viewerId: "owner",
			source: "agent",
		},
		{
			name: "the viewer's upload",
			attachment: { ...mockUpload, createdBy: "viewer" },
			viewerId: "viewer",
			source: "you",
		},
		{
			name: "an upload without an author, seen by the owner",
			attachment: mockUpload,
			viewerId: "owner",
			source: "you",
		},
		{
			name: "an upload without an author, seen by someone else",
			attachment: mockUpload,
			viewerId: "viewer",
			source: "team",
			authorName: "Alex Rivera",
		},
		{
			name: "the upload of an owner with no display name",
			attachment: { ...mockUpload, createdBy: "owner" },
			chat: { ...mockChat, owner_name: "" },
			viewerId: "viewer",
			source: "team",
			authorName: "alex",
		},
		{
			name: "an upload by someone the chat does not name",
			attachment: { ...mockUpload, createdBy: "admin" },
			viewerId: "owner",
			source: "team",
		},
	])(
		"sorts $name as $source",
		({ attachment, chat = mockChat, viewerId, source, authorName }) => {
			const { attachments } = getOverviewAttachments(
				[attachment],
				new Set(),
				chat,
				viewerId,
			);

			expect(
				attachments.map(({ source, authorName }) => ({ source, authorName })),
			).toEqual([{ source, authorName }]);
		},
	);

	it.each([
		{
			name: "drops the attachments whose stored file was evicted, and says so",
			attachments: [mockUpload, mockInlineUpload, mockEvictedUpload],
			hasEvictedAttachments: true,
		},
		{
			name: "keeps every attachment when no file was evicted",
			attachments: [mockUpload, mockInlineUpload],
			hasEvictedAttachments: false,
		},
	])("$name", ({ attachments, hasEvictedAttachments }) => {
		const overview = getOverviewAttachments(
			attachments,
			new Set(["evicted"]),
			mockChat,
			"owner",
		);

		expect({
			keys: overview.attachments.map(({ key }) => key),
			hasEvictedAttachments: overview.hasEvictedAttachments,
		}).toEqual({ keys: ["3:0", "2:0"], hasEvictedAttachments });
	});
});

const mockYourUpload: OverviewAttachment = { ...mockUpload, source: "you" };

const mockAgentFile: OverviewAttachment = {
	...mockUpload,
	key: "4:0",
	role: "assistant",
	source: "agent",
};

const mockNewerAgentFile: OverviewAttachment = { ...mockAgentFile, key: "5:0" };

describe("filterOverviewAttachments", () => {
	it.each<{
		name: string;
		attachments: OverviewAttachment[];
		selected: OverviewAttachmentFilter;
		hasMixedSources: boolean;
		options: [OverviewAttachmentFilter, number][];
		active: OverviewAttachmentFilter;
		keys: string[];
	}>([
		{
			name: "lists the selected source's attachments",
			attachments: [mockNewerAgentFile, mockAgentFile, mockYourUpload],
			selected: "agent",
			hasMixedSources: true,
			options: [
				["all", 3],
				["you", 1],
				["agent", 2],
			],
			active: "agent",
			keys: ["5:0", "4:0"],
		},
		{
			name: "falls back to every attachment when the selected source has none left",
			attachments: [mockNewerAgentFile, mockAgentFile, mockYourUpload],
			selected: "team",
			hasMixedSources: true,
			options: [
				["all", 3],
				["you", 1],
				["agent", 2],
			],
			active: "all",
			keys: ["5:0", "4:0", "3:0"],
		},
		{
			name: "does not filter attachments that all have the selected source",
			attachments: [mockNewerAgentFile, mockAgentFile],
			selected: "agent",
			hasMixedSources: false,
			options: [
				["all", 2],
				["agent", 2],
			],
			active: "all",
			keys: ["5:0", "4:0"],
		},
	])(
		"$name",
		({ attachments, selected, hasMixedSources, options, active, keys }) => {
			const filter = filterOverviewAttachments(attachments, selected);

			expect({
				hasMixedSources: filter.hasMixedSources,
				options: filter.options.map(({ value, count }) => [value, count]),
				active: filter.active,
				keys: filter.attachments.map(({ key }) => key),
			}).toEqual({ hasMixedSources, options, active, keys });
		},
	);
});
