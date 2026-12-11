import { describe, expect, it } from "vitest";
import type { Chat } from "#/api/typesGenerated";
import { MockChat } from "#/testHelpers/chatEntities";
import { sortChatsInListOrder } from "./chatListOrder";

describe("sortChatsInListOrder", () => {
	it("lists the viewer's pinned chats in pin order, then the rest by most recent activity", () => {
		const now = Date.now();
		const mockChatActiveAt = (id: string, msAgo: number): Chat => ({
			...MockChat,
			id,
			pin_order: 0,
			updated_at: new Date(now - msAgo).toISOString(),
		});
		const mockSecondPin: Chat = {
			...mockChatActiveAt("second-pin", 0),
			pin_order: 2,
		};
		const mockFirstPin: Chat = {
			...mockChatActiveAt("first-pin", 90_000),
			pin_order: 1,
		};
		// Pin order is the owner's, so this chat is not pinned for the viewer.
		const mockOtherOwnerPin: Chat = {
			...mockChatActiveAt("other-owner-pin", 30_000),
			owner_id: "other-owner",
			pin_order: 1,
		};
		const mockEarlierChat = mockChatActiveAt("earlier-chat", 60_000);
		// A watch event wrote a newer updated_at into this cached row without
		// moving it up the list.
		const mockUpdatedChat = mockChatActiveAt("updated-chat", 0);

		const sorted = sortChatsInListOrder(
			[
				mockSecondPin,
				mockEarlierChat,
				mockOtherOwnerPin,
				mockFirstPin,
				mockUpdatedChat,
			],
			MockChat.owner_id,
		);

		expect(sorted.map((chat) => chat.id)).toEqual([
			"first-pin",
			"second-pin",
			"updated-chat",
			"other-owner-pin",
			"earlier-chat",
		]);
	});
});
