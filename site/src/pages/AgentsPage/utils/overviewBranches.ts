import type { ChatDiffStatus } from "#/api/typesGenerated";
import {
	isSelectableRef,
	primaryRefIdFor,
	viewIdFor,
} from "../components/GitPanel/gitViews";
import { parseRepoOrigin } from "./originRepoLabel";
import { parsePullRequestUrl, prNumber } from "./pullRequest";

const branchRepo = (status: ChatDiffStatus) => {
	if (status.remote_origin) return parseRepoOrigin(status.remote_origin);
	const pr = parsePullRequestUrl(status.url);
	if (!pr || !status.url) return null;
	return { host: new URL(status.url).host, path: `${pr.owner}/${pr.repo}` };
};

const branchState = (status: ChatDiffStatus, number: string | undefined) => {
	if (!number)
		return status.git_branch || status.head_branch ? "branch" : "detached";
	if (status.pull_request_state === "merged") return "merged";
	if (status.pull_request_state === "closed") return "closed";
	if (status.pull_request_state !== "open") return "unknown";
	if (status.pull_request_draft) return "draft";
	if (status.changes_requested) return "changes";
	if (status.approved) return "approved";
	return "review";
};

const stateLabels = {
	branch: "No PR",
	detached: "Detached HEAD",
	merged: "Merged",
	closed: "Closed",
	draft: "Draft",
	changes: "Changes requested",
	approved: "Approved",
	review: "In review",
	unknown: "Unknown",
};

/** A repository's host-qualified identity and its shortest unambiguous label. */
type OverviewBranchRepo = { id: string; label: string };

/** One tracked ref and its Git panel target. */
export type OverviewBranch = {
	status: ChatDiffStatus;
	id: string;
	repo: OverviewBranchRepo | null;
	label: string;
	state: keyof typeof stateLabels;
	subtitle: string;
	isSelectable: boolean;
};

const summarize = (rows: readonly OverviewBranch[]) => {
	const approved = rows.filter((row) => row.state === "approved").length;
	if (approved) return `${approved} approved`;
	const inReview = rows.filter(
		(row) => row.state === "review" || row.state === "changes",
	).length;
	if (inReview) return `${inReview} in review`;
	const drafts = rows.filter((row) => row.state === "draft").length;
	if (drafts) return `${drafts} ${drafts === 1 ? "draft" : "drafts"}`;
	return rows.some((row) => row.state === "unknown")
		? "Status unknown"
		: "No open PRs";
};

const priority = {
	approved: 0,
	changes: 1,
	review: 2,
	draft: 3,
	branch: 4,
	detached: 4,
	unknown: 5,
	merged: 6,
	closed: 7,
} satisfies Record<OverviewBranch["state"], number>;

const orderBranches = (rows: OverviewBranch[], primaryId: string) => {
	// Only the primary ref has a last-report signal. Otherwise the newest
	// tracked open PR is the best indication of what the chat is working on.
	const open = rows.filter((row) =>
		["approved", "changes", "review", "draft"].includes(row.state),
	);
	const current = open.find((row) => row.id === primaryId) ?? open[0];
	rows.sort(
		(a, b) =>
			Number(b === current) - Number(a === current) ||
			priority[a.state] - priority[b.state],
	);
};

/**
 * Summarizes all tracked refs and puts the current open PR ahead of the
 * review queue. Only PRs spanning multiple repositories need repo labels.
 */
export function getOverviewBranches(
	statuses: readonly ChatDiffStatus[],
	primary: ChatDiffStatus | undefined,
) {
	const primaryId = primaryRefIdFor(primary);
	const repos = new Map<string, OverviewBranchRepo>();
	const pathCounts = new Map<string, number>();
	const prRepos = new Set<string>();
	// The API lists refs in first-report order, not last activity order.
	const rows = statuses.toReversed().map((status): OverviewBranch => {
		const number = prNumber(status);
		const origin = branchRepo(status);
		let repo = null;
		if (origin) {
			const { host, path } = origin;
			const id = `${host}/${path}`;
			repo = repos.get(id);
			if (!repo) {
				repo = { id, label: path };
				repos.set(id, repo);
				pathCounts.set(path, (pathCounts.get(path) ?? 0) + 1);
			}
			if (number) prRepos.add(id);
		}
		const state = branchState(status, number);
		return {
			status,
			id: viewIdFor(status),
			repo,
			label: number
				? `#${number} ${status.pull_request_title.trim() || "Pull request"}`
				: status.git_branch || status.head_branch || "No branch",
			state,
			subtitle: stateLabels[state],
			isSelectable: isSelectableRef(status, primaryId),
		};
	});
	// Only qualify paths shared by multiple hosts.
	for (const repo of repos.values()) {
		if (pathCounts.get(repo.label) !== 1) repo.label = repo.id;
	}
	orderBranches(rows, primaryId);
	const count = rows.length === 1 ? "1 branch" : `${rows.length} branches`;
	return {
		title: repos.size > 1 ? `${count} in ${repos.size} repos` : count,
		summary: summarize(rows),
		showRepoNames: prRepos.size > 1,
		rows,
	};
}
