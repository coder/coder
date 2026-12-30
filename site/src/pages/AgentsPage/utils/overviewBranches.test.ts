import type { ChatDiffStatus } from "#/api/typesGenerated";
import { MockChatDiffStatus } from "#/testHelpers/chatEntities";
import { getOverviewBranches } from "./overviewBranches";

const mockDraftPR: ChatDiffStatus = {
	...MockChatDiffStatus,
	git_branch: "work-10",
	pr_number: 10,
	pull_request_draft: true,
};
const mockApprovedPR: ChatDiffStatus = {
	...MockChatDiffStatus,
	git_branch: "work-11",
	pr_number: 11,
	approved: true,
};
const mockChangesPR: ChatDiffStatus = {
	...MockChatDiffStatus,
	git_branch: "work-12",
	pr_number: 12,
	changes_requested: true,
};

it("keeps the last reported open PR ahead of approvals and orders ties by chat recency", () => {
	const { rows } = getOverviewBranches(
		[
			mockDraftPR,
			mockApprovedPR,
			mockChangesPR,
			{ ...mockApprovedPR, git_branch: "work-13", pr_number: 13 },
			{ ...mockDraftPR, git_branch: "work-14", pr_number: 14 },
			MockChatDiffStatus,
		],
		mockDraftPR,
	);
	expect(rows.map((row) => row.status.pr_number)).toEqual([
		10, 13, 11, 12, 123, 14,
	]);
});

it("falls back to the newest tracked open PR when the primary has merged", () => {
	const mockMergedPR: ChatDiffStatus = {
		...mockApprovedPR,
		git_branch: "merged",
		pr_number: 20,
		pull_request_state: "merged",
	};
	const { rows } = getOverviewBranches(
		[
			mockApprovedPR,
			mockChangesPR,
			MockChatDiffStatus,
			mockDraftPR,
			mockMergedPR,
			{
				...MockChatDiffStatus,
				git_branch: "closed",
				pr_number: 21,
				pull_request_state: "closed",
			},
			{
				...MockChatDiffStatus,
				git_branch: "unknown",
				pr_number: 22,
				pull_request_state: undefined,
			},
			{
				...MockChatDiffStatus,
				git_branch: "docs",
				pr_number: undefined,
				url: undefined,
				pull_request_state: undefined,
			},
		],
		mockMergedPR,
	);
	expect(rows.map((row) => row.state)).toEqual([
		"draft",
		"approved",
		"changes",
		"review",
		"branch",
		"unknown",
		"merged",
		"closed",
	]);
});
