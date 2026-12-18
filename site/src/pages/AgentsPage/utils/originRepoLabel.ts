import { parseURL } from "#/utils/uri";

/** Extracts the Git host and repository path from a clone URL or scp-style remote. */
export const parseRepoOrigin = (origin: string) => {
	// Without a username, URL treats the host in host:owner/repo as a scheme.
	const scp = /^(?:[^/@:]+@)?([^/:]+):(?!\/\/)(.+)$/.exec(origin);
	const url = scp ? undefined : parseURL(origin);
	const host = (scp?.[1] ?? url?.host ?? "").toLowerCase();
	const path = scp?.[2] ?? url?.pathname ?? origin;

	// A URL path starts with a slash, and an origin can end with one.
	// Dropping empty segments removes both from the label.
	let repoPath = path.split("/").filter(Boolean).join("/");

	// Clone URLs often end in ".git", but the repository name does not
	// include it.
	if (repoPath.endsWith(".git")) {
		repoPath = repoPath.slice(0, -".git".length);
	}

	// A host-only origin has no path, so show the origin itself.
	return { host, path: repoPath || origin };
};

/** The repository path without its host or clone suffix. */
export const originRepoLabel = (origin: string): string =>
	parseRepoOrigin(origin).path;
