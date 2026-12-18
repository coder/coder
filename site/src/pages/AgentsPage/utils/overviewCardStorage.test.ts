import {
	collapsedSectionsStorageKey,
	getPersistedCollapsedSections,
	setPersistedSectionCollapsed,
} from "./overviewCardStorage";

afterEach(() => {
	localStorage.clear();
});

describe("collapsed overview sections", () => {
	it("starts with branches collapsed and remembers expanding them", () => {
		expect(getPersistedCollapsedSections("chat-1")).toEqual(["pull_requests"]);
		setPersistedSectionCollapsed("chat-1", "pull_requests", false);
		expect(getPersistedCollapsedSections("chat-1")).toEqual([]);
	});

	it("remembers each chat's collapsed sections separately", () => {
		setPersistedSectionCollapsed("chat-1", "subagents", true);
		setPersistedSectionCollapsed("chat-1", "repositories", true);
		setPersistedSectionCollapsed("chat-2", "attachments", true);

		expect(getPersistedCollapsedSections("chat-1")).toEqual([
			"repositories",
			"pull_requests",
			"subagents",
		]);
		expect(getPersistedCollapsedSections("chat-2")).toEqual([
			"pull_requests",
			"attachments",
		]);
	});

	it("forgets the chat changed longest ago past 100 chats", () => {
		for (let index = 0; index <= 100; index++) {
			setPersistedSectionCollapsed(`chat-${index}`, "subagents", true);
		}

		expect(getPersistedCollapsedSections("chat-0")).toEqual(["pull_requests"]);
		expect(getPersistedCollapsedSections("chat-1")).toEqual([
			"pull_requests",
			"subagents",
		]);
		expect(getPersistedCollapsedSections("chat-100")).toEqual([
			"pull_requests",
			"subagents",
		]);
	});

	it("keeps no entry for a chat back at its defaults", () => {
		setPersistedSectionCollapsed("chat-1", "subagents", true);
		setPersistedSectionCollapsed("chat-1", "subagents", false);

		expect(localStorage.getItem(collapsedSectionsStorageKey)).toBe("{}");
	});

	it.each([
		{ name: "invalid JSON", stored: "{" },
		{ name: "a non-object", stored: "null" },
		{ name: "a chat without a list", stored: '{"chat-1":"subagents"}' },
	])("treats $name as nothing stored", ({ stored }) => {
		localStorage.setItem(collapsedSectionsStorageKey, stored);

		expect(getPersistedCollapsedSections("chat-1")).toEqual(["pull_requests"]);
		setPersistedSectionCollapsed("chat-2", "subagents", true);
		expect(getPersistedCollapsedSections("chat-2")).toEqual([
			"pull_requests",
			"subagents",
		]);
	});
});
