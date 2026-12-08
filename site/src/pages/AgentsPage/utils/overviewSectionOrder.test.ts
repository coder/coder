import type { ChatOverviewSection } from "#/api/typesGenerated";
import {
	defaultOverviewSectionOrder,
	moveOverviewSection,
} from "./overviewSectionOrder";

describe("moveOverviewSection", () => {
	it.each<{
		name: string;
		shown: ChatOverviewSection[];
		from: number;
		to: number;
		expected: ChatOverviewSection[];
	}>([
		{
			name: "moves a section down when the card shows every section",
			shown: ["repositories", "pull_requests", "subagents", "attachments"],
			from: 0,
			to: 2,
			expected: ["pull_requests", "subagents", "repositories", "attachments"],
		},
		{
			name: "moves a section up when the card shows every section",
			shown: ["repositories", "pull_requests", "subagents", "attachments"],
			from: 3,
			to: 1,
			expected: ["repositories", "attachments", "pull_requests", "subagents"],
		},
		{
			name: "keeps the place of the sections the card does not show",
			shown: ["repositories", "attachments"],
			from: 0,
			to: 1,
			expected: ["attachments", "pull_requests", "subagents", "repositories"],
		},
	])("$name", ({ shown, from, to, expected }) => {
		expect(
			moveOverviewSection(defaultOverviewSectionOrder, shown, from, to),
		).toEqual(expected);
	});
});
