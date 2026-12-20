import type { ChatDiffStatus } from "#/api/typesGenerated";
import { parseURL } from "#/utils/uri";
import { parseRepoOrigin } from "./originRepoLabel";

const repoContentRoutePattern =
	/\/(?:tree|blob|compare|commit|commits|branches|releases|tags|wiki)\//;

// A Gitea ref route must follow at least the owner and repository.
const giteaRefRoutePattern =
	/^\/(?:[^/]+\/){2,}(?:src|raw|media|blame)\/(?:branch|commit|tag)\//;

/**
 * Reads the owner, repository, and number from a GitHub-style or Gitea-style PR URL.
 * A matching clone origin can disambiguate a Gitea deployment prefix from a ref route.
 */
export const parsePullRequestUrl = (
	url: string | null | undefined,
	remoteOrigin?: string,
): { owner: string; repo: string; number: string } | null => {
	if (!url) {
		return null;
	}

	const parsedUrl = parseURL(url);
	if (!parsedUrl) {
		return null;
	}

	const { host, hostname, pathname } = parsedUrl;
	const segments = pathname.split("/").filter(Boolean);
	if (segments.length < 4) {
		return null;
	}
	const origin = remoteOrigin ? parseRepoOrigin(remoteOrigin) : undefined;
	const originUrl = remoteOrigin ? parseURL(remoteOrigin) : undefined;
	// An SSH port identifies the clone service, not the web deployment.
	const matchesHost =
		originUrl?.protocol === "ssh:"
			? originUrl.hostname.toLowerCase() === hostname.toLowerCase()
			: origin?.host === host;
	const knownRepoPath =
		origin && matchesHost && segments.join("/").startsWith(`${origin.path}/`)
			? origin.path
			: undefined;

	// A deployment prefix can itself contain a numeric pull marker.
	const pullSegmentIndex = segments.findLastIndex((segment, index) => {
		if (index < 2 || (segment !== "pull" && segment !== "pulls")) {
			return false;
		}

		const number = segments.at(index + 1);
		if (!number || !/^\d+$/.test(number)) {
			return false;
		}

		const repoPath = segments.slice(0, index).join("/");
		if (knownRepoPath && repoPath !== knownRepoPath) {
			return false;
		}
		// An exact origin match disambiguates ref-shaped deployment prefixes.
		if (segment === "pulls" && knownRepoPath) {
			return true;
		}

		const leadingPath = `/${repoPath}/`;
		if (repoContentRoutePattern.test(leadingPath)) {
			return false;
		}
		if (segment === "pull") {
			return true;
		}

		// A marker in the deployment prefix can precede the actual ref route.
		const trailingPath = `/${segments.slice(index + 2).join("/")}/`;
		return (
			!giteaRefRoutePattern.test(leadingPath) &&
			!giteaRefRoutePattern.test(trailingPath)
		);
	});
	if (pullSegmentIndex === -1) {
		return null;
	}

	const number = segments.at(pullSegmentIndex + 1);
	if (!number) {
		return null;
	}

	return {
		owner: segments.at(pullSegmentIndex - 2) ?? "",
		repo: segments.at(pullSegmentIndex - 1) ?? "",
		number,
	};
};

/** Legacy rows predate the pr_number column, so their number comes from the URL. */
export const prNumber = (status: ChatDiffStatus): string | undefined =>
	status.pr_number?.toString() ??
	parsePullRequestUrl(status.url, status.remote_origin)?.number;
