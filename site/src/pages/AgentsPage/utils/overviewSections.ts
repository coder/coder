/** The overview card's sections, in their default order. */
export const overviewSectionIds = [
	"repositories",
	"pull_requests",
	"subagents",
	"attachments",
] as const;

/** Names one section, in storage as well as in the card. */
export type OverviewSectionId = (typeof overviewSectionIds)[number];

/** What the card calls each section. */
export const overviewSectionNames: Record<OverviewSectionId, string> = {
	repositories: "Repositories",
	pull_requests: "Pull requests",
	subagents: "Subagents",
	attachments: "Attachments",
};
