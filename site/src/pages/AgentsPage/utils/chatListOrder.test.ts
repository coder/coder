import { describe, expect, it } from "vitest";
import type { Chat } from "#/api/typesGenerated";
import { MockChat } from "#/testHelpers/chatEntities";
import { sortChatsInListOrder } from "./chatListOrder";

describe("sortChatsInListOrder", () => {
	it("lists the viewer's pinned chats in pin order, then the rest by most recent turn", () => {
		const mockSecondPin: Chat = {
			...MockChat,
			id: "second-pin",
			pin_order: 2,
			turn_started_at: "2026-01-01T00:05:00.000Z",
		};
		const mockFirstPin: Chat = {
			...MockChat,
			id: "first-pin",
			pin_order: 1,
			turn_started_at: "2026-01-01T00:01:00.000Z",
		};
		// Pin order is the owner's, so this chat is not pinned for the viewer.
		const mockOtherOwnerPin: Chat = {
			...MockChat,
			id: "other-owner-pin",
			owner_id: "other-owner",
			pin_order: 1,
			turn_started_at: "2026-01-01T00:03:00.000Z",
		};
		const mockEarlierChat: Chat = {
			...MockChat,
			id: "earlier-chat",
			pin_order: 0,
			turn_started_at: "2026-01-01T00:02:00.000Z",
		};
		// A watch event wrote a newer turn_started_at into this cached row without
		// moving it up the list.
		const mockUpdatedChat: Chat = {
			...MockChat,
			id: "updated-chat",
			pin_order: 0,
			turn_started_at: "2026-01-01T00:04:00.000Z",
		};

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
