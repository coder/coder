package gitprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/promoauth"
)

// githubPullRequestMaxAge bounds how long a cached pull snapshot can be reused
// when the issue endpoint returns 304. Pull-only updates (such as base branch
// pushes changing diff stats) do not change the issue ETag; one hour keeps
// those fields reasonably current without polling the pull endpoint on every
// refresh.
const githubPullRequestMaxAge = time.Hour

// githubIssueRejectionTTL bounds how long a rejected issue request (403, 404,
// or 410) is remembered for a token and repository before retrying the issue
// endpoint. One hour avoids sending repeated failing issue requests on every
// refresh while still picking up restored issue permissions within an hour.
const githubIssueRejectionTTL = time.Hour

type githubPullRequest struct {
	Title        string    `json:"title"`
	State        string    `json:"state"`
	Merged       bool      `json:"merged"`
	Draft        bool      `json:"draft"`
	Additions    int32     `json:"additions"`
	Deletions    int32     `json:"deletions"`
	ChangedFiles int32     `json:"changed_files"`
	Number       int       `json:"number"`
	Commits      int32     `json:"commits"`
	UpdatedAt    time.Time `json:"updated_at"`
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

type githubIssueState struct {
	Title       string    `json:"title"`
	State       string    `json:"state"`
	Draft       bool      `json:"draft"`
	UpdatedAt   time.Time `json:"updated_at"`
	PullRequest struct {
		MergedAt *time.Time `json:"merged_at"`
	} `json:"pull_request"`
	User struct {
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
	} `json:"user"`
}

// githubPullRequestSnapshot is the JSON projection stored under the issue's
// cache key, validated by the issue ETag on the cache entry. PullETag validates
// conditional requests to the pull endpoint itself. Only fields needed for
// PRStatus and issue comparison are decoded, keeping large PR descriptions and
// embedded repository payloads out of the cache.
type githubPullRequestSnapshot struct {
	Pull     githubPullRequest `json:"pull"`
	Issue    githubIssueState  `json:"issue"`
	PullETag string            `json:"pull_etag"`
}

type githubPullRequestLookup struct {
	token         string
	issueEndpoint string
	pullEndpoint  string
	snapshotKey   string
	rejectionKey  string
}

type githubIssueResult struct {
	state    githubIssueState
	etag     string
	rejected bool
	// unchanged is true when the issue endpoint returned 304 Not Modified.
	unchanged bool
}

// fetchPullRequest returns the GitHub pull request fields while avoiding
// unnecessary requests to /pulls/N. GitHub serves every pull request at
// /issues/N as well; unlike /pulls/N, the issue response omits embedded
// repository metadata, so unrelated pushes to the repository do not churn its
// ETag. When /issues/N returns 304 Not Modified (which does not count against
// the primary GitHub rate limit) and the cached snapshot is still fresh, the
// cached pull fields are reused without requesting /pulls/N. If the token
// cannot read issues, lookups fall back directly to /pulls/N.
func (g *githubProvider) fetchPullRequest(
	ctx context.Context,
	token string,
	ref PRRef,
	pullEndpoint string,
) (githubPullRequest, error) {
	lookup := g.pullRequestLookup(token, ref, pullEndpoint)

	entry, haveCached := g.cache.loadEntry(lookup.snapshotKey)
	var snapshot githubPullRequestSnapshot
	if haveCached {
		if err := json.Unmarshal(entry.body, &snapshot); err != nil {
			return githubPullRequest{}, xerrors.Errorf("decode cached github pull request: %w", err)
		}
	}

	if g.cache.active(lookup.rejectionKey, g.clock.Now()) {
		issue := githubIssueResult{}
		return g.fetchAndStorePull(ctx, lookup, snapshot, issue)
	}

	issue, err := g.checkIssue(ctx, lookup, entry.etag, snapshot.Issue)
	if err != nil {
		return githubPullRequest{}, err
	}
	if issue.unchanged && g.snapshotFresh(entry, snapshot) {
		return snapshot.Pull, nil
	}

	return g.fetchAndStorePull(ctx, lookup, snapshot, issue)
}

// snapshotFresh reports whether a cached snapshot can be reused after an
// unchanged issue response. A merged pull's head SHA, diff stats, and commit
// count can no longer change, so a merged snapshot that agrees with its issue
// never needs the hourly pull re-check.
func (g *githubProvider) snapshotFresh(entry cachedResponse, snapshot githubPullRequestSnapshot) bool {
	if snapshot.Pull.Merged && pullMatchesIssue(snapshot.Pull, snapshot.Issue) {
		return true
	}
	return g.clock.Now().Before(entry.expiresAt)
}

func (g *githubProvider) pullRequestLookup(token string, ref PRRef, pullEndpoint string) githubPullRequestLookup {
	owner := url.PathEscape(ref.Owner)
	repo := url.PathEscape(ref.Repo)
	repositoryEndpoint := fmt.Sprintf("%s/repos/%s/%s", g.apiBaseURL, owner, repo)
	issueEndpoint := fmt.Sprintf("%s/issues/%d", repositoryEndpoint, ref.Number)

	// GitHub matches owner and repository names case-insensitively, so
	// references that differ only in case share one rejection marker.
	normalizedRepository := strings.ToLower(repositoryEndpoint)

	return githubPullRequestLookup{
		token:         token,
		issueEndpoint: issueEndpoint,
		pullEndpoint:  pullEndpoint,
		snapshotKey:   responseCacheKey(issueEndpoint, token),
		// Prefix the key so a repository rejection marker cannot collide with
		// cached responses for /repos/owner/repo.
		rejectionKey: "issue-rejection:" + responseCacheKey(normalizedRepository, token),
	}
}

// checkIssue fetches the issue endpoint, sending If-None-Match when etag is
// non-empty. A 304 Not Modified returns previous as the issue state; a 403,
// 404, or 410 without a rate-limit retry time returns rejected=true instead of
// an error so the lookup can fall back to the pull endpoint.
func (g *githubProvider) checkIssue(
	ctx context.Context,
	lookup githubPullRequestLookup,
	etag string,
	previous githubIssueState,
) (githubIssueResult, error) {
	resp, err := g.requestJSON(
		ctx,
		lookup.issueEndpoint,
		lookup.token,
		etag,
		promoauth.SourceGitProviderIssue,
	)
	if err != nil {
		if isIssueRejection(resp, err) {
			return githubIssueResult{rejected: true}, nil
		}
		return githubIssueResult{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return githubIssueResult{
			state:     previous,
			etag:      etag,
			unchanged: true,
		}, nil
	}

	var state githubIssueState
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		return githubIssueResult{}, xerrors.Errorf("decode github issue: %w", err)
	}
	return githubIssueResult{
		state: state,
		etag:  resp.Header.Get("ETag"),
	}, nil
}

// isIssueRejection reports whether an issue error indicates missing issue
// access (403, 404, or 410) rather than a rate limit or transport failure.
// GitHub can return 403 for tokens without issues:read, 404 for hidden issues
// or fine-grained tokens, and 410 when repository issues are disabled.
func isIssueRejection(resp *http.Response, err error) bool {
	if resp == nil {
		return false
	}
	var rateLimitErr *RateLimitError
	if errors.As(err, &rateLimitErr) {
		return false
	}

	switch resp.StatusCode {
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	default:
		return false
	}
}

// fetchAndStorePull fetches the pull endpoint and updates the cached snapshot.
// When the issue endpoint rejected the request, it also records a repository
// rejection marker once the pull request succeeds.
func (g *githubProvider) fetchAndStorePull(
	ctx context.Context,
	lookup githubPullRequestLookup,
	snapshot githubPullRequestSnapshot,
	issue githubIssueResult,
) (githubPullRequest, error) {
	checkedAt := g.clock.Now()
	pull, pullETag, err := g.requestPull(ctx, lookup, snapshot)
	if err != nil {
		return githubPullRequest{}, err
	}

	snapshot.Pull = pull
	snapshot.PullETag = pullETag
	snapshot.Issue = issue.state

	// Leave expiresAt zero when the pull disagrees with the issue so the next
	// lookup fetches the pull again even if the issue returns 304.
	var expiresAt time.Time
	if pullMatchesIssue(pull, issue.state) {
		expiresAt = checkedAt.Add(githubPullRequestMaxAge)
	}

	projection, err := json.Marshal(snapshot)
	if err != nil {
		return githubPullRequest{}, xerrors.Errorf("encode github pull request snapshot: %w", err)
	}

	// Record the rejection only after the pull succeeds; if the pull also fails
	// (for example, a deleted PR or revoked token), the failure is not specific
	// to the issue endpoint and must not disable issue checks for the repo.
	if issue.rejected {
		g.cache.storeEntry(cachedResponse{
			key:       lookup.rejectionKey,
			expiresAt: checkedAt.Add(githubIssueRejectionTTL),
		})
	}
	g.cache.storeEntry(cachedResponse{
		key:       lookup.snapshotKey,
		etag:      issue.etag,
		body:      projection,
		expiresAt: expiresAt,
	})
	return pull, nil
}

// requestPull fetches the pull endpoint, sending If-None-Match when
// cached.PullETag is non-empty, and returns the pull with its ETag. On 304 Not
// Modified it returns cached.Pull.
func (g *githubProvider) requestPull(
	ctx context.Context,
	lookup githubPullRequestLookup,
	cached githubPullRequestSnapshot,
) (githubPullRequest, string, error) {
	resp, err := g.requestJSON(
		ctx,
		lookup.pullEndpoint,
		lookup.token,
		cached.PullETag,
		promoauth.SourceGitProviderPullRequest,
	)
	if err != nil {
		return githubPullRequest{}, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		if cached.PullETag == "" {
			return githubPullRequest{}, "", xerrors.New("github pull request returned 304 without a cached pull validator")
		}
		return cached.Pull, cached.PullETag, nil
	}

	var pull githubPullRequest
	if err := json.NewDecoder(resp.Body).Decode(&pull); err != nil {
		return githubPullRequest{}, "", xerrors.Errorf("decode github pull request: %w", err)
	}
	return pull, resp.Header.Get("ETag"), nil
}

// pullMatchesIssue reports whether pull reflects every PR field shared with
// issue. GitHub's /issues/N and /pulls/N endpoints can briefly disagree right
// after a change; caching a lagging pull under the newer issue's ETag would
// hide the update behind subsequent 304 issue responses until the snapshot
// expired.
func pullMatchesIssue(pull githubPullRequest, issue githubIssueState) bool {
	return !issue.UpdatedAt.IsZero() &&
		!pull.UpdatedAt.Before(issue.UpdatedAt) &&
		pull.Title == issue.Title &&
		pull.State == issue.State &&
		pull.Draft == issue.Draft &&
		pull.Merged == (issue.PullRequest.MergedAt != nil) &&
		pull.User == issue.User
}
