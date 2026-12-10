import { describe, expect, it } from "vitest";
import type { Chat } from "#/api/typesGenerated";
import { MockChat } from "#/testHelpers/chatEntities";
import { toSectionedChatIds } from "./chatSections";

describe("toSectionedChatIds", () => {
	it("lists each section's most recently active chat first", () => {
		const now = Date.now();
		const mockEarlierChat: Chat = {
			...MockChat,
			id: "earlier-chat",
			turn_started_at: new Date(now - 60_000).toISOString(),
		};
		// A watch event wrote a newer turn_started_at into this cached row without
		// moving it to the top of the list.
		const mockUpdatedChat: Chat = {
			...MockChat,
			id: "updated-chat",
			turn_started_at: new Date(now).toISOString(),
		};

		const entries = toSectionedChatIds(
			[mockEarlierChat, mockUpdatedChat],
			[],
			"date",
		);

		expect(entries.map((entry) => entry.id)).toEqual([
			mockUpdatedChat.id,
			mockEarlierChat.id,
		]);
	});
});
