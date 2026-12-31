import { describe, expect, it } from "vitest";
import { parsePullRequestUrl } from "./pullRequest";

describe("parsePullRequestUrl", () => {
	it("parses canonical GitHub pull request URLs", () => {
		expect(
			parsePullRequestUrl("https://github.com/coder/coder/pull/42"),
		).toEqual({
			owner: "coder",
			repo: "coder",
			number: "42",
		});
	});

	it("parses pull request URLs behind enterprise path prefixes", () => {
		expect(
			parsePullRequestUrl("https://git.example.com/git/org/repo/pull/42"),
		).toEqual({
			owner: "org",
			repo: "repo",
			number: "42",
		});
	});

	it("parses pull request URLs with suffix pages", () => {
		expect(
			parsePullRequestUrl("https://github.com/coder/coder/pull/42/files"),
		).toEqual({
			owner: "coder",
			repo: "coder",
			number: "42",
		});
	});

	it("parses enterprise pull request URLs with suffix pages", () => {
		expect(
			parsePullRequestUrl("https://git.example.com/git/org/repo/pull/42/files"),
		).toEqual({
			owner: "org",
			repo: "repo",
			number: "42",
		});
	});

	it("parses Gitea and Forgejo pull request URLs", () => {
		expect(
			parsePullRequestUrl(
				"https://git.example.com/forgejo/org/repo/pulls/42/files",
			),
		).toEqual({
			owner: "org",
			repo: "repo",
			number: "42",
		});
	});

	it("ignores Gitea branch URLs that contain pull-like path segments", () => {
		expect(
			parsePullRequestUrl(
				"https://git.example.com/org/repo/src/branch/feature/pulls/123",
			),
		).toBeNull();
	});

	it("ignores Gitea commit URLs that contain pull-like path segments", () => {
		expect(
			parsePullRequestUrl(
				"https://git.example.com/org/repo/src/commit/abc123/pulls/1",
			),
		).toBeNull();
	});

	it("parses pull request URLs whose repository is named src", () => {
		expect(
			parsePullRequestUrl("https://github.example.com/acme/src/pull/42"),
		).toEqual({
			owner: "acme",
			repo: "src",
			number: "42",
		});
	});

	it("parses pull request URLs whose owner is named src", () => {
		expect(
			parsePullRequestUrl("https://github.example.com/src/repo/pull/7"),
		).toEqual({
			owner: "src",
			repo: "repo",
			number: "7",
		});
	});

	it("parses pull request URLs behind a path prefix named src", () => {
		expect(
			parsePullRequestUrl("https://git.example.com/src/org/repo/pulls/3"),
		).toEqual({
			owner: "org",
			repo: "repo",
			number: "3",
		});
	});

	it.each([
		[
			"an owner and repo named like a ref route",
			"https://github.example.com/src/tag/pull/42",
			"src",
			"tag",
		],
		[
			"a deep GitHub deployment prefix named like a Gitea ref route",
			"https://github.example.com/team/project/src/tag/org/repo/pull/42",
			"org",
			"repo",
		],
		[
			"a deployment prefix named like a ref route",
			"https://git.example.com/src/tag/org/repo/pulls/42",
			"org",
			"repo",
		],
		[
			"a numeric pull marker in a deployment prefix",
			"https://git.example.com/forge/site/pulls/7/org/repo/pulls/42",
			"org",
			"repo",
		],
	])("parses pull request URLs with %s", (_case, url, owner, repo) => {
		expect(parsePullRequestUrl(url)).toEqual({ owner, repo, number: "42" });
	});

	it.each(["tag", "commit"])(
		"uses the clone origin to distinguish a Gitea deployment prefix from a %s route",
		(refType) => {
			const repoPath = `team/project/src/${refType}/org/repo`;
			const url = `https://git.example.com/${repoPath}/pulls/42`;
			expect(
				parsePullRequestUrl(url, `https://git.example.com/${repoPath}.git`),
			).toEqual({ owner: "org", repo: "repo", number: "42" });
			expect(parsePullRequestUrl(url)).toBeNull();
			expect(
				parsePullRequestUrl(url, "https://git.example.com/team/project.git"),
			).toBeNull();
			expect(
				parsePullRequestUrl(url, `https://other.example.com/${repoPath}.git`),
			).toBeNull();
		},
	);

	it("matches an SSH clone origin with a different port on the same hostname", () => {
		const repoPath = "team/project/src/tag/org/repo";
		const url = `https://git.example.com:8443/${repoPath}/pulls/42`;
		expect(
			parsePullRequestUrl(
				url,
				`ssh://git@git.example.com:2222/${repoPath}.git`,
			),
		).toEqual({ owner: "org", repo: "repo", number: "42" });
		expect(
			parsePullRequestUrl(url, `https://git.example.com:8443/${repoPath}.git`),
		).toEqual({ owner: "org", repo: "repo", number: "42" });
		expect(
			parsePullRequestUrl(url, `https://git.example.com:9443/${repoPath}.git`),
		).toBeNull();
	});

	it.each(["src/tag/ref", "src/tag/ref/pull/42"])(
		"ignores %s in a known repository behind a numeric pull marker",
		(sourcePath) => {
			const repoUrl = "https://git.example.com/forge/site/pulls/7/org/repo";
			expect(
				parsePullRequestUrl(`${repoUrl}/${sourcePath}`, `${repoUrl}.git`),
			).toBeNull();
		},
	);

	it("ignores an earlier pull marker when the URL leads to a Gitea source route", () => {
		expect(
			parsePullRequestUrl(
				"https://git.example.com/forge/site/pulls/7/org/repo/src/branch/feature/pulls/42",
			),
		).toBeNull();
	});

	it("ignores branch URLs that only contain pull-like path segments", () => {
		expect(
			parsePullRequestUrl(
				"https://github.com/coder/coder/tree/feature/pull/123/fix",
			),
		).toBeNull();
	});

	it("ignores non-pull request repository pages", () => {
		expect(
			parsePullRequestUrl(
				"https://git.example.com/git/org/repo/compare/main...feature",
			),
		).toBeNull();
	});
});
