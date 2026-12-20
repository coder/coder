package gitprovider

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/xerrors"
)

const defaultGiteaAPIBaseURL = "https://gitea.com/api/v1"

type giteaURLs struct {
	apiBaseURL string
	// webBaseURL retains the instance subpath, if any.
	webBaseURL string
}

func newGiteaURLs(apiBaseURL string) (giteaURLs, error) {
	if apiBaseURL == "" {
		apiBaseURL = defaultGiteaAPIBaseURL
	}
	apiBaseURL = strings.TrimRight(apiBaseURL, "/")
	web, err := url.Parse(apiBaseURL)
	if err != nil || web.Host == "" || (web.Scheme != "https" && web.Scheme != "http") {
		return giteaURLs{}, xerrors.Errorf("invalid gitea api base url %q", apiBaseURL)
	}
	web.Path = strings.TrimSuffix(strings.TrimSuffix(web.Path, "/api/v1"), "/")
	web.RawQuery = ""
	web.Fragment = ""

	return giteaURLs{
		apiBaseURL: apiBaseURL,
		webBaseURL: web.String(),
	}, nil
}

// webURL returns the parsed web base URL. It never fails because the
// constructor validated it.
func (g *giteaURLs) webURL() *url.URL {
	u, _ := url.Parse(g.webBaseURL)
	return u
}

// repoPath extracts "owner/repo" from a web URL path, stripping the
// instance subpath. Gitea and Forgejo have no nested groups, so the
// result must be exactly two segments, optionally followed by rest.
func (g *giteaURLs) repoPath(path string) (owner, repo, rest string, ok bool) {
	base := strings.TrimSuffix(g.webURL().Path, "/")
	path, ok = strings.CutPrefix(path, base+"/")
	if !ok {
		return "", "", "", false
	}
	owner, after, found := strings.Cut(path, "/")
	if !found {
		return "", "", "", false
	}
	repo, rest, _ = strings.Cut(after, "/")
	repo = strings.TrimSuffix(repo, ".git")
	if owner == "" || repo == "" {
		return "", "", "", false
	}
	return owner, repo, rest, true
}

// ParseRepositoryOrigin recognizes HTTPS and SSH remotes for the configured instance.
func (g *giteaURLs) ParseRepositoryOrigin(raw string) (owner, repo, normalizedOrigin string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", false
	}
	web := g.webURL()

	// SSH remotes never include the HTTP subpath.
	if path, matched := parseSSHOrigin(raw, web.Host); matched {
		owner, repo = splitOwnerRepo(path)
		if owner == "" || repo == "" || strings.Contains(owner, "/") {
			return "", "", "", false
		}
		return owner, repo, g.BuildRepositoryURL(owner, repo), true
	}

	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.EqualFold(u.Host, web.Host) {
		return "", "", "", false
	}
	owner, repo, rest, ok := g.repoPath(strings.TrimSuffix(u.Path, "/"))
	if !ok || rest != "" {
		return "", "", "", false
	}
	return owner, repo, g.BuildRepositoryURL(owner, repo), true
}

// ParsePullRequestURL identifies a pull request on the configured instance.
func (g *giteaURLs) ParsePullRequestURL(raw string) (PRRef, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !strings.EqualFold(u.Host, g.webURL().Host) {
		return PRRef{}, false
	}
	owner, repo, rest, ok := g.repoPath(u.Path)
	if !ok {
		return PRRef{}, false
	}
	// Pull request URLs are /{owner}/{repo}/pulls/{index}, optionally
	// followed by a tab such as /files.
	numStr, ok := strings.CutPrefix(rest, "pulls/")
	if !ok {
		return PRRef{}, false
	}
	numStr, _, _ = strings.Cut(numStr, "/")
	number, err := strconv.Atoi(numStr)
	if err != nil || number <= 0 {
		return PRRef{}, false
	}
	return PRRef{Owner: owner, Repo: repo, Number: number}, true
}

// NormalizePullRequestURL returns the canonical web URL for a pull request.
func (g *giteaURLs) NormalizePullRequestURL(raw string) string {
	ref, ok := g.ParsePullRequestURL(strings.TrimRight(
		strings.TrimSpace(raw),
		trailingPunctuation,
	))
	if !ok {
		return ""
	}
	return g.BuildPullRequestURL(ref)
}

// BuildBranchURL returns the web URL for a branch, retaining slashes in its name.
func (g *giteaURLs) BuildBranchURL(owner, repo, branch string) string {
	owner = strings.TrimSpace(owner)
	repo = strings.TrimSpace(repo)
	branch = strings.TrimSpace(branch)
	if owner == "" || repo == "" || branch == "" {
		return ""
	}
	return fmt.Sprintf(
		"%s/%s/%s/src/branch/%s",
		g.webBaseURL,
		url.PathEscape(owner),
		url.PathEscape(repo),
		escapePathPreserveSlashes(branch),
	)
}

// BuildRepositoryURL returns the web URL for a repository.
func (g *giteaURLs) BuildRepositoryURL(owner, repo string) string {
	owner = strings.TrimSpace(owner)
	repo = strings.TrimSpace(repo)
	if owner == "" || repo == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s", g.webBaseURL, url.PathEscape(owner), url.PathEscape(repo))
}

// BuildPullRequestURL returns the web URL for a pull request.
func (g *giteaURLs) BuildPullRequestURL(ref PRRef) string {
	if ref.Owner == "" || ref.Repo == "" || ref.Number <= 0 {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/pulls/%d", g.webBaseURL, url.PathEscape(ref.Owner), url.PathEscape(ref.Repo), ref.Number)
}

func (g *giteaURLs) repoAPIURL(owner, repo string) string {
	return fmt.Sprintf("%s/repos/%s/%s", g.apiBaseURL, url.PathEscape(owner), url.PathEscape(repo))
}
