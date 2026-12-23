import {
	moveOverviewSection,
	resolveOverviewSectionOrder,
} from "./overviewSections";

describe("resolveOverviewSectionOrder", () => {
	it.each([
		{
			name: "nothing stored",
			stored: [],
			expected: ["repositories", "pull_requests", "subagents", "attachments"],
		},
		{
			name: "a full stored order",
			stored: ["attachments", "subagents", "pull_requests", "repositories"],
			expected: ["attachments", "subagents", "pull_requests", "repositories"],
		},
		{
			name: "a stored order with an unknown section and two missing ones",
			stored: ["subagents", "removed_section", "repositories"],
			expected: ["subagents", "repositories", "pull_requests", "attachments"],
		},
	])("returns every section for $name", ({ stored, expected }) => {
		expect(resolveOverviewSectionOrder(stored)).toEqual(expected);
	});
});

describe("moveOverviewSection", () => {
	it("keeps hidden sections in their slots", () => {
		expect(
			moveOverviewSection(
				["repositories", "pull_requests", "subagents", "attachments"],
				["repositories", "subagents", "attachments"],
				2,
				0,
			),
		).toEqual(["attachments", "pull_requests", "repositories", "subagents"]);
	});

	it("returns nothing when the section stays in place", () => {
		expect(
			moveOverviewSection(
				["repositories", "pull_requests", "subagents", "attachments"],
				["repositories", "subagents"],
				1,
				1,
			),
		).toBeUndefined();
	});
});
