import {
	collapsedOverviewSectionsStorageKeyPrefix,
	getPersistedCollapsedOverviewSections,
	savePersistedCollapsedOverviewSections,
} from "./overviewCardStorage";

describe("collapsed overview sections", () => {
	beforeEach(() => {
		localStorage.clear();
	});

	it("keeps each chat's sections apart", () => {
		savePersistedCollapsedOverviewSections("chat-a", ["repositories"]);
		savePersistedCollapsedOverviewSections("chat-b", ["attachments"]);

		expect(getPersistedCollapsedOverviewSections("chat-a")).toEqual([
			"repositories",
		]);
		expect(getPersistedCollapsedOverviewSections("chat-b")).toEqual([
			"attachments",
		]);
		expect(getPersistedCollapsedOverviewSections("chat-c")).toEqual([]);
	});

	it("keeps no entry for a chat without collapsed sections", () => {
		savePersistedCollapsedOverviewSections("chat-a", ["subagents"]);
		savePersistedCollapsedOverviewSections("chat-a", []);

		expect(localStorage).toHaveLength(0);
	});

	it.each([
		{ name: "malformed JSON", stored: "{", expected: [] },
		{ name: "a value that is not a list", stored: '"subagents"', expected: [] },
		{
			name: "a section this version does not have",
			stored: '["files", "subagents"]',
			expected: ["subagents"],
		},
	])("reads $expected from $name", ({ stored, expected }) => {
		localStorage.setItem(
			`${collapsedOverviewSectionsStorageKeyPrefix}chat-a`,
			stored,
		);

		expect(getPersistedCollapsedOverviewSections("chat-a")).toEqual(expected);
	});
});
