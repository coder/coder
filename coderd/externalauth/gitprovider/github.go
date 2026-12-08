package gitprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/promoauth"
	"github.com/coder/coder/v2/coderd/util/xhttp"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/quartz"
)

const (
	defaultGitHubAPIBaseURL = "https://api.github.com"
)

type githubProvider struct {
	apiBaseURL     string
	webBaseURL     string
	httpClient     *http.Client
	clock          quartz.Clock
	requestMetrics promoauth.InstrumentedOAuth2Config

	// cache stores ETags and response bodies so JSON reads can be
	// issued as conditional requests, letting unchanged pull
	// requests return 304 Not Modified instead of a full body.
	cache *responseCache

	// Compiled per-instance to support GitHub Enterprise hosts.
	pullRequestPathPattern   *regexp.Regexp
	repositoryHTTPSPattern   *regexp.Regexp
	repositorySSHPathPattern *regexp.Regexp
}

func newGitHub(apiBaseURL string, httpClient *http.Client, clock quartz.Clock, requestMetrics promoauth.InstrumentedOAuth2Config) (Provider, error) {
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
		apiBaseURL:     apiBaseURL,
		webBaseURL:     webBaseURL,
		httpClient:     httpClient,
		clock:          clock,
		requestMetrics: requestMetrics,
		cache:          newResponseCache(defaultResponseCacheEntries),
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

	if err := g.decodeJSON(ctx, requestURL, token, &pulls, promoauth.SourceGitProviderListPullRequests); err != nil {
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
	if err := g.decodeJSON(ctx, pullEndpoint, token, &pull, promoauth.SourceGitProviderPullRequest); err != nil {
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
		promoauth.SourceGitProviderReviews,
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
) (string, error) {
	return g.fetchDiff(ctx, g.pullRequestAPIURL(ref), token, promoauth.SourceGitProviderPullRequestDiff)
}

func (g *githubProvider) pullRequestAPIURL(ref PRRef) string {
	return fmt.Sprintf("%s/repos/%s/%s/pulls/%d", g.apiBaseURL, url.PathEscape(ref.Owner), url.PathEscape(ref.Repo), ref.Number)
}

func (g *githubProvider) FetchPullRequestDiffWithHead(ctx context.Context, token string, ref PRRef) (diff, headSHA string, err error) {
	requestURL := g.pullRequestAPIURL(ref)
	type revision struct {
		SHA string `json:"sha"`
	}
	type snapshot struct {
		Base revision `json:"base"`
		Head revision `json:"head"`
	}
	readSnapshot := func() (snapshot, bool) {
		var rev snapshot
		body, _, err := g.fetchExpansionBody(ctx, requestURL, token, "application/vnd.github+json", MaxDiffSize)
		ok := err == nil && json.Unmarshal(body, &rev) == nil && IsCommitSHA(rev.Base.SHA) && IsCommitSHA(rev.Head.SHA)
		return rev, ok
	}

	before, known := readSnapshot()
	diff, err = g.fetchDiff(ctx, requestURL, token, promoauth.SourceGitProviderPullRequestDiff)
	if err != nil || !known {
		return diff, "", err
	}
	// The PR diff is live. Only advertise its head if both revisions
	// still match after fetching the patch.
	if after, ok := readSnapshot(); ok && after == before {
		return diff, before.Head.SHA, nil
	}
	return diff, "", nil
}

func (g *githubProvider) FetchBranchDiff(ctx context.Context, token string, ref BranchRef) (string, error) {
	diff, _, err := g.fetchBranchDiff(ctx, token, ref, false)
	return diff, err
}

func (g *githubProvider) FetchBranchDiffWithHead(ctx context.Context, token string, ref BranchRef) (diff, headSHA string, err error) {
	return g.fetchBranchDiff(ctx, token, ref, true)
}

//nolint:revive // withHead enables the optional head lookup for expansion.
func (g *githubProvider) fetchBranchDiff(ctx context.Context, token string, ref BranchRef, withHead bool) (string, string, error) {
	if ref.Owner == "" || ref.Repo == "" || ref.Branch == "" {
		return "", "", nil
	}

	var repository struct {
		DefaultBranch string `json:"default_branch"`
	}
	repositoryURL := fmt.Sprintf("%s/repos/%s/%s", g.apiBaseURL, url.PathEscape(ref.Owner), url.PathEscape(ref.Repo))
	if err := g.decodeJSON(ctx, repositoryURL, token, &repository, promoauth.SourceGitProviderRepository); err != nil {
		return "", "", err
	}
	defaultBranch := strings.TrimSpace(repository.DefaultBranch)
	if defaultBranch == "" {
		return "", "", xerrors.New("github repository default branch is empty")
	}

	compareURL := repositoryURL + "/compare/" + url.PathEscape(defaultBranch) + "..."
	if withHead && ref.Branch != defaultBranch {
		body, _, err := g.fetchExpansionBody(ctx, repositoryURL+"/commits/"+url.PathEscape(ref.Branch), token, "application/vnd.github.sha", 128)
		if sha := strings.TrimSpace(string(body)); err == nil && IsCommitSHA(sha) {
			if diff, err := g.fetchDiff(ctx, compareURL+sha, token, promoauth.SourceGitProviderBranchDiff); err == nil {
				return diff, sha, nil
			}
		}
	}
	// A failure to resolve an expandable snapshot must not hide the patch.
	diff, err := g.fetchDiff(ctx, compareURL+url.PathEscape(ref.Branch), token, promoauth.SourceGitProviderBranchDiff)
	return diff, "", err
}

func (g *githubProvider) FetchFileContents(ctx context.Context, token string, ref FileRef) ([]byte, error) {
	if token == "" {
		return nil, ErrUnauthorized
	}
	if !fs.ValidPath(ref.Path) || ref.Path == "." || !IsCommitSHA(ref.SHA) {
		return nil, xerrors.New("invalid repository file path or commit SHA")
	}
	for _, part := range []string{ref.Owner, ref.Repo} {
		if part == "" || part == "." || part == ".." {
			return nil, xerrors.New("invalid repository owner or name")
		}
	}
	requestURL := fmt.Sprintf("%s/repos/%s/%s/contents/%s?ref=%s", g.apiBaseURL,
		url.PathEscape(ref.Owner), url.PathEscape(ref.Repo), escapePathPreserveSlashes(ref.Path), url.QueryEscape(ref.SHA))
	contents, contentType, err := g.fetchExpansionBody(ctx, requestURL, token, "application/vnd.github.raw", codersdk.ChatDiffFileMaxSize)
	if err != nil {
		return nil, err
	}
	// GitHub may return metadata instead of raw bytes for non-file entries.
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil && mediaType == "application/json" {
		return nil, ErrNotRegularFile
	}
	if bytes.HasPrefix(contents, []byte("version https://git-lfs.github.com/spec/v1")) {
		return nil, ErrFileStoredInLFS
	}
	return contents, nil
}

// fetchExpansionBody reads a bounded response without using the provider's
// JSON cache. Refuse redirects so file expansion makes only one request.
func (g *githubProvider) fetchExpansionBody(ctx context.Context, requestURL, token, accept string, limit int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, "", xerrors.Errorf("create GitHub expansion request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "coder-chat-diff")
	req.Header.Set("Cache-Control", "no-cache, no-store")
	client := *g.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if client.Timeout == 0 || client.Timeout > 30*time.Second {
		client.Timeout = 30 * time.Second
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", xerrors.Errorf("execute GitHub expansion request: %w", err)
	}
	defer resp.Body.Close()

	if xhttp.IsRateLimited(resp) {
		if rlErr := checkRateLimitError(resp, g.clock, "X-Ratelimit-Reset", "X-Ratelimit-Remaining"); rlErr != nil {
			return nil, "", rlErr
		}
		return nil, "", &RateLimitError{RetryAfter: g.clock.Now().Add(time.Minute + RateLimitPadding)}
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, "", ErrFileNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, "", ErrUnauthorized
	default:
		return nil, "", xerrors.Errorf("GitHub expansion request failed with status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", xerrors.Errorf("read GitHub expansion response: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, "", ErrFileTooLarge
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func (g *githubProvider) decodeJSON(
	ctx context.Context,
	requestURL string,
	token string,
	dest any,
	source promoauth.Oauth2Source,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return xerrors.Errorf("create github request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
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

	resp, err := g.do(ctx, req, source)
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
		if rlErr := checkRateLimitError(resp, g.clock, "X-Ratelimit-Reset", "X-Ratelimit-Remaining"); rlErr != nil {
			return rlErr
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if readErr != nil {
			err := xerrors.Errorf(
				"github request failed with status %d",
				resp.StatusCode,
			)
			return rejectedOrOriginal(resp, err)
		}
		err := xerrors.Errorf(
			"github request failed with status %d: %s",
			resp.StatusCode,
			strings.TrimSpace(string(body)),
		)
		return rejectedOrOriginal(resp, err)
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

func (g *githubProvider) do(ctx context.Context, req *http.Request, source promoauth.Oauth2Source) (*http.Response, error) {
	if g.requestMetrics == nil {
		return g.httpClient.Do(req)
	}
	// promoauth.Config.Do instruments the client stored under
	// oauth2.HTTPClient in ctx, and a default client when there is none.
	ctx = context.WithValue(ctx, oauth2.HTTPClient, g.httpClient)
	return g.requestMetrics.Do(ctx, source, req)
}

func (g *githubProvider) fetchDiff(
	ctx context.Context,
	requestURL string,
	token string,
	source promoauth.Oauth2Source,
) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return "", xerrors.Errorf("create github diff request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github.diff")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "coder-chat-diff")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := g.do(ctx, req, source)
	if err != nil {
		return "", xerrors.Errorf("execute github diff request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if rlErr := checkRateLimitError(resp, g.clock, "X-Ratelimit-Reset", "X-Ratelimit-Remaining"); rlErr != nil {
			return "", rlErr
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if readErr != nil {
			err := xerrors.Errorf("github diff request failed with status %d", resp.StatusCode)
			return "", rejectedOrOriginal(resp, err)
		}
		err := xerrors.Errorf(
			"github diff request failed with status %d: %s",
			resp.StatusCode,
			strings.TrimSpace(string(body)),
		)
		return "", rejectedOrOriginal(resp, err)
	}

	// Read one extra byte beyond MaxDiffSize so we can detect
	// whether the diff exceeds the limit. LimitReader stops us
	// allocating an arbitrarily large buffer by accident.
	buf, err := io.ReadAll(io.LimitReader(resp.Body, MaxDiffSize+1))
	if err != nil {
		return "", xerrors.Errorf("read github diff response: %w", err)
	}
	if len(buf) > MaxDiffSize {
		return "", ErrDiffTooLarge
	}
	return string(buf), nil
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
