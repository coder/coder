import {
	collapsedSectionsStorageKey,
	getPersistedCollapsedSections,
	togglePersistedCollapsedSection,
} from "./overviewCardStorage";

afterEach(() => {
	localStorage.clear();
});

describe("collapsed overview sections", () => {
	it("starts a chat with every section expanded", () => {
		expect(getPersistedCollapsedSections("chat-1")).toEqual([]);
	});

	it("remembers each chat's collapsed sections separately", () => {
		togglePersistedCollapsedSection("chat-1", "subagents");
		togglePersistedCollapsedSection("chat-1", "repositories");
		togglePersistedCollapsedSection("chat-2", "attachments");

		expect(getPersistedCollapsedSections("chat-1")).toEqual([
			"repositories",
			"subagents",
		]);
		expect(getPersistedCollapsedSections("chat-2")).toEqual(["attachments"]);
	});

	it("expands a collapsed section again", () => {
		togglePersistedCollapsedSection("chat-1", "subagents");

		expect(togglePersistedCollapsedSection("chat-1", "subagents")).toEqual([]);
		expect(getPersistedCollapsedSections("chat-1")).toEqual([]);
	});

	it("forgets the chat changed longest ago past 100 chats", () => {
		for (let index = 0; index <= 100; index++) {
			togglePersistedCollapsedSection(`chat-${index}`, "subagents");
		}

		expect(getPersistedCollapsedSections("chat-0")).toEqual([]);
		expect(getPersistedCollapsedSections("chat-1")).toEqual(["subagents"]);
		expect(getPersistedCollapsedSections("chat-100")).toEqual(["subagents"]);
	});

	it.each([
		{ name: "invalid JSON", stored: "{" },
		{ name: "a non-object", stored: "null" },
		{ name: "a chat without a list", stored: '{"chat-1":"subagents"}' },
	])("treats $name as nothing stored", ({ stored }) => {
		localStorage.setItem(collapsedSectionsStorageKey, stored);

		expect(getPersistedCollapsedSections("chat-1")).toEqual([]);
		expect(togglePersistedCollapsedSection("chat-1", "subagents")).toEqual([
			"subagents",
		]);
	});
});
