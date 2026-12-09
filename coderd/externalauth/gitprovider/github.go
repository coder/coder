package gitprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/quartz"
)

const (
	defaultGitHubAPIBaseURL = "https://api.github.com"
	lfsPointerPrefix        = "version https://git-lfs.github.com/spec/v1"

	// Leave room for whitespace around the SHA in the raw response.
	maxCommitSHAResponseSize = 128
)

var errResponseTooLarge = xerrors.New("github response exceeds size limit")

type githubProvider struct {
	apiBaseURL string
	webBaseURL string
	httpClient *http.Client
	clock      quartz.Clock

	// cache stores ETags and response bodies so JSON reads can be
	// issued as conditional requests, letting unchanged pull
	// requests return 304 Not Modified instead of a full body.
	cache *responseCache

	// Compiled per-instance to support GitHub Enterprise hosts.
	pullRequestPathPattern   *regexp.Regexp
	repositoryHTTPSPattern   *regexp.Regexp
	repositorySSHPathPattern *regexp.Regexp
}

func newGitHub(apiBaseURL string, httpClient *http.Client, clock quartz.Clock) (Provider, error) {
	if apiBaseURL == "" {
		apiBaseURL = defaultGitHubAPIBaseURL
	}
	apiBaseURL = strings.TrimRight(apiBaseURL, "/")
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	// Derive the web base URL from the API base URL.
	// github.com: api.github.com → github.com
	// GHE: ghes.corp.com/api/v3 → ghes.corp.com
	webBaseURL := deriveWebBaseURL(apiBaseURL)

	// Parse the host for regex construction.
	host := extractHost(webBaseURL)

	// Escape the host for use in regex patterns.
	escapedHost := regexp.QuoteMeta(host)

	return &githubProvider{
		apiBaseURL: apiBaseURL,
		webBaseURL: webBaseURL,
		httpClient: httpClient,
		clock:      clock,
		cache:      newResponseCache(defaultResponseCacheEntries),
		pullRequestPathPattern: regexp.MustCompile(
			`^https://` + escapedHost + `/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull/([0-9]+)(?:[/?#].*)?$`,
		),
		repositoryHTTPSPattern: regexp.MustCompile(
			`^https://` + escapedHost + `/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`,
		),
		repositorySSHPathPattern: regexp.MustCompile(
			`^(?:ssh://)?git@` + escapedHost + `[:/]([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`,
		),
	}, nil
}

// deriveWebBaseURL converts a GitHub API base URL to the
// corresponding web base URL.
//
// github.com:  https://api.github.com       → https://github.com
// GHE:         https://ghes.corp.com/api/v3 → https://ghes.corp.com
func deriveWebBaseURL(apiBaseURL string) string {
	u, err := url.Parse(apiBaseURL)
	if err != nil {
		return "https://github.com"
	}

	// Standard github.com: API host is api.github.com.
	if strings.EqualFold(u.Host, "api.github.com") {
		return "https://github.com"
	}

	// GHE: strip /api/v3 path suffix.
	u.Path = strings.TrimSuffix(u.Path, "/api/v3")
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u.String()
}

// extractHost returns the host portion of a URL.
func extractHost(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "github.com"
	}
	return u.Host
}

func (g *githubProvider) ParseRepositoryOrigin(raw string) (owner string, repo string, normalizedOrigin string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", false
	}

	matches := g.repositoryHTTPSPattern.FindStringSubmatch(raw)
	if len(matches) != 3 {
		matches = g.repositorySSHPathPattern.FindStringSubmatch(raw)
	}
	if len(matches) != 3 {
		return "", "", "", false
	}

	owner = strings.TrimSpace(matches[1])
	repo = strings.TrimSpace(matches[2])
	repo = strings.TrimSuffix(repo, ".git")
	if owner == "" || repo == "" {
		return "", "", "", false
	}

	return owner, repo, fmt.Sprintf("%s/%s/%s", g.webBaseURL, url.PathEscape(owner), url.PathEscape(repo)), true
}

func (g *githubProvider) ParsePullRequestURL(raw string) (PRRef, bool) {
	matches := g.pullRequestPathPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if len(matches) != 4 {
		return PRRef{}, false
	}

	number, err := strconv.Atoi(matches[3])
	if err != nil {
		return PRRef{}, false
	}

	return PRRef{
		Owner:  matches[1],
		Repo:   matches[2],
		Number: number,
	}, true
}

func (g *githubProvider) NormalizePullRequestURL(raw string) string {
	ref, ok := g.ParsePullRequestURL(strings.TrimRight(
		strings.TrimSpace(raw),
		trailingPunctuation,
	))
	if !ok {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/pull/%d", g.webBaseURL, url.PathEscape(ref.Owner), url.PathEscape(ref.Repo), ref.Number)
}

// escapePathPreserveSlashes escapes each segment of a path
// individually, preserving `/` separators. This is needed for
// web URLs where GitHub expects literal slashes (e.g.
// /tree/feat/new-thing).
func escapePathPreserveSlashes(s string) string {
	segments := strings.Split(s, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	return strings.Join(segments, "/")
}

func (g *githubProvider) BuildBranchURL(owner string, repo string, branch string) string {
	owner = strings.TrimSpace(owner)
	repo = strings.TrimSpace(repo)
	branch = strings.TrimSpace(branch)
	if owner == "" || repo == "" || branch == "" {
		return ""
	}

	return fmt.Sprintf(
		"%s/%s/%s/tree/%s",
		g.webBaseURL,
		url.PathEscape(owner),
		url.PathEscape(repo),
		escapePathPreserveSlashes(branch),
	)
}

func (g *githubProvider) BuildRepositoryURL(owner string, repo string) string {
	owner = strings.TrimSpace(owner)
	repo = strings.TrimSpace(repo)
	if owner == "" || repo == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s", g.webBaseURL, url.PathEscape(owner), url.PathEscape(repo))
}

func (g *githubProvider) BuildPullRequestURL(ref PRRef) string {
	if ref.Owner == "" || ref.Repo == "" || ref.Number <= 0 {
		return ""
	}
	return fmt.Sprintf("%s/%s/%s/pull/%d", g.webBaseURL, url.PathEscape(ref.Owner), url.PathEscape(ref.Repo), ref.Number)
}

func (g *githubProvider) ResolveBranchPullRequest(
	ctx context.Context,
	token string,
	ref BranchRef,
) (*PRRef, error) {
	if ref.Owner == "" || ref.Repo == "" || ref.Branch == "" {
		return nil, nil //nolint:nilnil // Provider contract: nil, nil means no open PR.
	}

	query := url.Values{}
	query.Set("state", "open")
	query.Set("head", fmt.Sprintf("%s:%s", ref.Owner, ref.Branch))
	query.Set("sort", "updated")
	query.Set("direction", "desc")
	query.Set("per_page", "1")

	requestURL := fmt.Sprintf(
		"%s/repos/%s/%s/pulls?%s",
		g.apiBaseURL,
		url.PathEscape(ref.Owner),
		url.PathEscape(ref.Repo),
		query.Encode(),
	)

	var pulls []struct {
		HTMLURL string `json:"html_url"`
		Number  int    `json:"number"`
	}

	if err := g.decodeJSON(ctx, requestURL, token, &pulls, defaultCache); err != nil {
		return nil, err
	}
	if len(pulls) == 0 {
		return nil, nil //nolint:nilnil // Provider contract: nil, nil means no open PR.
	}

	prRef, ok := g.ParsePullRequestURL(pulls[0].HTMLURL)
	if !ok {
		return nil, nil //nolint:nilnil // Provider contract: nil, nil means no open PR.
	}
	return &prRef, nil
}

func (g *githubProvider) FetchPullRequestStatus(
	ctx context.Context,
	token string,
	ref PRRef,
) (*PRStatus, error) {
	pullEndpoint := fmt.Sprintf(
		"%s/repos/%s/%s/pulls/%d",
		g.apiBaseURL,
		url.PathEscape(ref.Owner),
		url.PathEscape(ref.Repo),
		ref.Number,
	)

	var pull struct {
		Title        string `json:"title"`
		State        string `json:"state"`
		Merged       bool   `json:"merged"`
		Draft        bool   `json:"draft"`
		Additions    int32  `json:"additions"`
		Deletions    int32  `json:"deletions"`
		ChangedFiles int32  `json:"changed_files"`
		Number       int    `json:"number"`
		Commits      int32  `json:"commits"`
		Head         struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
		User struct {
			Login     string `json:"login"`
			AvatarURL string `json:"avatar_url"`
		} `json:"user"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	}
	if err := g.decodeJSON(ctx, pullEndpoint, token, &pull, defaultCache); err != nil {
		return nil, err
	}

	var reviews []struct {
		ID    int64  `json:"id"`
		State string `json:"state"`
		User  struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	// GitHub returns at most 100 reviews per page. We do not
	// paginate because PRs with >100 reviews are extremely rare,
	// and the cost of multiple API calls per refresh is not
	// justified. If needed, pagination can be added later.
	if err := g.decodeJSON(
		ctx,
		pullEndpoint+"/reviews?per_page=100",
		token,
		&reviews,
		defaultCache,
	); err != nil {
		return nil, err
	}

	state := PRState(strings.ToLower(strings.TrimSpace(pull.State)))
	if pull.Merged {
		state = PRStateMerged
	}

	reviewInfo := summarizeReviews(reviews)

	return &PRStatus{
		Title:      pull.Title,
		State:      state,
		Draft:      pull.Draft,
		HeadSHA:    pull.Head.SHA,
		HeadBranch: pull.Head.Ref,
		DiffStats: DiffStats{
			Additions:    pull.Additions,
			Deletions:    pull.Deletions,
			ChangedFiles: pull.ChangedFiles,
		},
		ChangesRequested: reviewInfo.changesRequested,
		Approved:         reviewInfo.approved,
		ReviewerCount:    reviewInfo.reviewerCount,
		AuthorLogin:      pull.User.Login,
		AuthorAvatarURL:  pull.User.AvatarURL,
		BaseBranch:       pull.Base.Ref,
		PRNumber:         pull.Number,
		Commits:          pull.Commits,
		FetchedAt:        g.clock.Now().UTC(),
	}, nil
}

func (g *githubProvider) FetchPullRequestDiff(
	ctx context.Context,
	token string,
	ref PRRef,
) (Diff, error) {
	requestURL := fmt.Sprintf(
		"%s/repos/%s/%s/pulls/%d",
		g.apiBaseURL,
		url.PathEscape(ref.Owner),
		url.PathEscape(ref.Repo),
		ref.Number,
	)

	type commit struct {
		SHA string `json:"sha"`
	}
	type snapshot struct {
		Base commit `json:"base"`
		Head commit `json:"head"`
	}
	var before, after snapshot
	if err := g.decodeJSON(ctx, requestURL, token, &before, revalidateCache); err != nil {
		return Diff{}, xerrors.Errorf("read pull request metadata: %w", err)
	}
	contents, err := g.fetchDiff(ctx, requestURL, token, revalidateCache)
	if err != nil {
		return Diff{}, xerrors.Errorf("fetch pull request diff: %w", err)
	}

	// The PR diff is not pinned to a commit. Only enable file expansion
	// when both commits still match after reading the diff.
	result := Diff{Contents: contents}
	if err := g.decodeJSON(ctx, requestURL, token, &after, revalidateCache); err == nil &&
		before == after && IsCommitSHA(before.Base.SHA) && IsCommitSHA(before.Head.SHA) {
		result.HeadSHA = before.Head.SHA
	}
	return result, nil
}

func (g *githubProvider) FetchBranchDiff(
	ctx context.Context,
	token string,
	ref BranchRef,
) (Diff, error) {
	if ref.Owner == "" || ref.Repo == "" || ref.Branch == "" {
		return Diff{}, nil
	}

	var repository struct {
		DefaultBranch string `json:"default_branch"`
	}

	repositoryURL := fmt.Sprintf(
		"%s/repos/%s/%s",
		g.apiBaseURL,
		url.PathEscape(ref.Owner),
		url.PathEscape(ref.Repo),
	)
	if err := g.decodeJSON(ctx, repositoryURL, token, &repository, defaultCache); err != nil {
		return Diff{}, xerrors.Errorf("read repository metadata: %w", err)
	}
	defaultBranch := strings.TrimSpace(repository.DefaultBranch)
	if defaultBranch == "" {
		return Diff{}, xerrors.New("github repository default branch is empty")
	}

	// Compare against the resolved commit instead of the branch, so the
	// diff matches the reported head SHA.
	shaBody, _, err := g.fetchBody(
		ctx,
		fmt.Sprintf(
			"%s/repos/%s/%s/commits/%s",
			g.apiBaseURL,
			url.PathEscape(ref.Owner),
			url.PathEscape(ref.Repo),
			url.PathEscape(ref.Branch),
		),
		token,
		"application/vnd.github.sha",
		maxCommitSHAResponseSize,
		defaultCache,
	)
	if err != nil {
		if xerrors.Is(err, errResponseTooLarge) {
			return Diff{}, xerrors.New("github branch commit response is not a SHA")
		}
		return Diff{}, xerrors.Errorf("resolve head commit of branch %q: %w", ref.Branch, err)
	}
	headSHA := strings.TrimSpace(string(shaBody))
	if !IsCommitSHA(headSHA) {
		return Diff{}, xerrors.Errorf("github branch commit response is not a SHA: %q", headSHA)
	}

	requestURL := fmt.Sprintf(
		"%s/repos/%s/%s/compare/%s...%s",
		g.apiBaseURL,
		url.PathEscape(ref.Owner),
		url.PathEscape(ref.Repo),
		url.PathEscape(defaultBranch),
		headSHA,
	)

	contents, err := g.fetchDiff(ctx, requestURL, token, defaultCache)
	if err != nil {
		return Diff{}, xerrors.Errorf("compare branch with default branch: %w", err)
	}
	return Diff{Contents: contents, HeadSHA: headSHA}, nil
}

func (g *githubProvider) FetchFileContents(
	ctx context.Context,
	token string,
	ref FileRef,
) ([]byte, error) {
	if !fs.ValidPath(ref.Path) || ref.Path == "." {
		return nil, xerrors.New("invalid repository file path")
	}
	if !IsCommitSHA(ref.SHA) {
		return nil, xerrors.New("invalid commit SHA")
	}

	// URL path escaping does not escape dot segments.
	if ref.Owner == "." || ref.Owner == ".." || ref.Repo == "." || ref.Repo == ".." {
		return nil, xerrors.New("invalid repository owner or name")
	}

	requestURL := fmt.Sprintf(
		"%s/repos/%s/%s/contents/%s?ref=%s",
		g.apiBaseURL,
		url.PathEscape(ref.Owner),
		url.PathEscape(ref.Repo),
		escapePathPreserveSlashes(ref.Path),
		url.QueryEscape(ref.SHA),
	)

	contents, contentType, err := g.fetchBody(ctx, requestURL, token, "application/vnd.github.raw", MaxFileSize, defaultCache)
	if err != nil {
		if xerrors.Is(err, errResponseTooLarge) {
			return nil, ErrFileTooLarge
		}
		if respErr, ok := errors.AsType[*githubResponseError](err); ok {
			switch respErr.statusCode {
			case http.StatusNotFound:
				return nil, ErrFileNotFound
			case http.StatusUnauthorized, http.StatusForbidden:
				return nil, xerrors.Errorf("%s: %w", respErr.Error(), ErrUnauthorized)
			}
		}
		return nil, err
	}
	// For a submodule or directory, the contents API ignores the raw
	// media type and returns JSON metadata.
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil && mediaType == "application/json" {
		return nil, ErrNotRegularFile
	}
	// The contents API returns LFS pointers instead of the stored object.
	if bytes.HasPrefix(contents, []byte(lfsPointerPrefix)) {
		return nil, ErrFileStoredInLFS
	}
	return contents, nil
}

type githubCacheMode bool

const (
	defaultCache    githubCacheMode = false
	revalidateCache githubCacheMode = true
)

func (g *githubProvider) decodeJSON(
	ctx context.Context,
	requestURL string,
	token string,
	dest any,
	cacheMode githubCacheMode,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return xerrors.Errorf("create github request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if cacheMode == revalidateCache {
		req.Header.Set("Cache-Control", "no-cache")
	}
	req.Header.Set("User-Agent", "coder-chat-diff-status")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	// Issue a conditional request when we have a cached ETag for this
	// URL + auth scope. GitHub replies 304 Not Modified when nothing
	// changed, which is cheaper than a full body and does not count
	// against the primary REST rate limit.
	cacheKey := responseCacheKey(requestURL, token)
	var (
		cachedBody []byte
		haveCached bool
	)
	if etag, body, ok := g.cache.load(cacheKey); ok {
		req.Header.Set("If-None-Match", etag)
		cachedBody, haveCached = body, true
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return xerrors.Errorf("execute github request: %w", err)
	}
	defer resp.Body.Close()

	// Nothing changed since the cached response: reuse the stored body.
	if resp.StatusCode == http.StatusNotModified && haveCached {
		if err := json.Unmarshal(cachedBody, dest); err != nil {
			return xerrors.Errorf("decode cached github response: %w", err)
		}
		return nil
	}

	if resp.StatusCode != http.StatusOK {
		if rlErr := checkRateLimitError(resp, g.clock, githubRateLimitHeaders); rlErr != nil {
			return rlErr
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		if readErr != nil {
			return xerrors.Errorf(
				"github request failed with status %d",
				resp.StatusCode,
			)
		}
		return xerrors.Errorf(
			"github request failed with status %d: %s",
			resp.StatusCode,
			strings.TrimSpace(string(body)),
		)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return xerrors.Errorf("read github response: %w", err)
	}

	if err := json.Unmarshal(body, dest); err != nil {
		return xerrors.Errorf("decode github response: %w", err)
	}

	// Only cache bodies we could successfully decode, so a malformed
	// response does not poison the cache.
	g.cache.store(cacheKey, resp.Header.Get("ETag"), body)
	return nil
}

func (g *githubProvider) fetchDiff(
	ctx context.Context,
	requestURL string,
	token string,
	cacheMode githubCacheMode,
) (string, error) {
	buf, _, err := g.fetchBody(ctx, requestURL, token, "application/vnd.github.diff", MaxDiffSize, cacheMode)
	if err != nil {
		if xerrors.Is(err, errResponseTooLarge) {
			return "", ErrDiffTooLarge
		}
		return "", err
	}
	return string(buf), nil
}

func (g *githubProvider) fetchBody(
	ctx context.Context,
	requestURL string,
	token string,
	accept string,
	maxSize int64,
	cacheMode githubCacheMode,
) (body []byte, contentType string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, "", xerrors.Errorf("create github request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if cacheMode == revalidateCache {
		req.Header.Set("Cache-Control", "no-cache")
	}
	req.Header.Set("User-Agent", "coder-chat-diff")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, "", xerrors.Errorf("execute github request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if rlErr := checkRateLimitError(resp, g.clock, githubRateLimitHeaders); rlErr != nil {
			return nil, "", rlErr
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		if readErr != nil {
			return nil, "", &githubResponseError{statusCode: resp.StatusCode}
		}
		return nil, "", &githubResponseError{
			statusCode: resp.StatusCode,
			body:       strings.TrimSpace(string(body)),
		}
	}

	// Read one extra byte to detect an oversized body without buffering it all.
	buf, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return nil, "", xerrors.Errorf("read github response: %w", err)
	}
	if int64(len(buf)) > maxSize {
		return nil, "", errResponseTooLarge
	}
	return buf, resp.Header.Get("Content-Type"), nil
}

type githubResponseError struct {
	statusCode int
	body       string
}

func (e *githubResponseError) Error() string {
	if e.body == "" {
		return fmt.Sprintf("github request failed with status %d", e.statusCode)
	}
	return fmt.Sprintf("github request failed with status %d: %s", e.statusCode, e.body)
}

// reviewStats holds aggregated review statistics for a PR.
type reviewStats struct {
	changesRequested bool
	approved         bool
	reviewerCount    int32
}

// summarizeReviews extracts review statistics from a list of
// reviews. For each reviewer, only the latest decisive review
// (by ID) is considered. "Decisive" means APPROVED,
// CHANGES_REQUESTED, or DISMISSED.
func summarizeReviews(
	reviews []struct {
		ID    int64  `json:"id"`
		State string `json:"state"`
		User  struct {
			Login string `json:"login"`
		} `json:"user"`
	},
) reviewStats {
	type reviewerState struct {
		reviewID int64
		state    string
	}

	statesByReviewer := make(map[string]reviewerState)
	for _, review := range reviews {
		login := strings.ToLower(strings.TrimSpace(review.User.Login))
		if login == "" {
			continue
		}

		state := strings.ToUpper(strings.TrimSpace(review.State))
		switch state {
		case "CHANGES_REQUESTED", "APPROVED", "DISMISSED":
		default:
			continue
		}

		current, exists := statesByReviewer[login]
		if exists && current.reviewID > review.ID {
			continue
		}
		statesByReviewer[login] = reviewerState{
			reviewID: review.ID,
			state:    state,
		}
	}

	var result reviewStats
	result.reviewerCount = clampToInt32(int64(len(statesByReviewer)))

	hasApproval := false
	for _, state := range statesByReviewer {
		if state.state == "CHANGES_REQUESTED" {
			result.changesRequested = true
		}
		if state.state == "APPROVED" {
			hasApproval = true
		}
	}
	// Approved is true only when at least one reviewer approved
	// and no reviewer has outstanding changes requested.
	result.approved = hasApproval && !result.changesRequested

	return result
}
