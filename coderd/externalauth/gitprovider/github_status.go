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

// githubPullRequestMaxAge limits unseen pull-only changes to one hour while
// the issue is unchanged. Issue changes still trigger immediate pull fetches.
const githubPullRequestMaxAge = time.Hour

// githubIssueRejectionTTL bounds how long rejected issue access is remembered
// for a token and repository. Pulls are still fetched on every lookup, so one
// hour avoids repeated issue failures without delaying pull status changes.
// Evicting the marker permits an earlier issue request.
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
// cache key. The entry's etag is the issue ETag, and PullETag validates Pull.
// Descriptions and embedded repositories are not decoded, so they are not
// stored.
type githubPullRequestSnapshot struct {
	Pull     githubPullRequest `json:"pull"`
	Issue    githubIssueState  `json:"issue"`
	PullETag string            `json:"pull_etag"`
}

// githubPullRequestLookup holds the endpoints and cache keys for one pull
// request lookup.
type githubPullRequestLookup struct {
	token         string
	issueEndpoint string
	pullEndpoint  string
	// snapshotKey is the issue endpoint's cache key. Its entry holds the
	// githubPullRequestSnapshot.
	snapshotKey string
	// rejectionKey is the key of the repository's rejection marker.
	rejectionKey string
}

// githubIssueResult is the outcome of the issue step of a lookup.
type githubIssueResult struct {
	state    githubIssueState
	etag     string
	rejected bool
	// unchanged means the issue request returned 304.
	unchanged bool
}

// fetchPullRequest returns pull fields, using the issue endpoint as a gate.
// Embedded repository fields can change the pull ETag without changing the
// issue. An unchanged issue reuses the snapshot until its maximum age. When
// the token cannot read issues, the pull is requested on every lookup.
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

// snapshotFresh reports whether a snapshot can be reused while its issue is
// unchanged. A merged pull's head, diff stats and commit count no longer
// change, so a merged snapshot that agrees with its issue does not expire.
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

	// GitHub matches owner and repository names case-insensitively, so refs
	// that differ only in case share one rejection marker.
	normalizedRepository := strings.ToLower(repositoryEndpoint)

	return githubPullRequestLookup{
		token:         token,
		issueEndpoint: issueEndpoint,
		pullEndpoint:  pullEndpoint,
		snapshotKey:   responseCacheKey(issueEndpoint, token),
		rejectionKey:  "issue-rejection:" + responseCacheKey(normalizedRepository, token),
	}
}

// checkIssue requests the issue, conditional on etag. On 304 the result
// carries previous as its state.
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

// isIssueRejection reports whether resp is a 403, 404, or 410 without a
// usable retry time.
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

// fetchAndStorePull requests the pull and stores the updated snapshot, and
// the rejection marker when the issue request was rejected.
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

	// A snapshot that disagrees with the issue keeps a zero expiry, so the
	// next lookup requests the pull even when the issue returns 304.
	var expiresAt time.Time
	if pullMatchesIssue(pull, issue.state) {
		expiresAt = checkedAt.Add(githubPullRequestMaxAge)
	}

	projection, err := json.Marshal(snapshot)
	if err != nil {
		return githubPullRequest{}, xerrors.Errorf("encode github pull request snapshot: %w", err)
	}

	// Only a readable pull confirms that the rejection is specific to issues.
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

// requestPull requests the pull, conditional on cached.PullETag, and returns
// it with its ETag. On 304 it returns cached.Pull.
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

// pullMatchesIssue reports whether the pull response reflects the issue
// response, so the issue ETag can stand in for the pull until
// githubPullRequestMaxAge. They disagree when a newer issue is visible before
// the pull response catches up.
func pullMatchesIssue(pull githubPullRequest, issue githubIssueState) bool {
	return !issue.UpdatedAt.IsZero() &&
		!pull.UpdatedAt.Before(issue.UpdatedAt) &&
		pull.Title == issue.Title &&
		pull.State == issue.State &&
		pull.Draft == issue.Draft &&
		pull.Merged == (issue.PullRequest.MergedAt != nil) &&
		pull.User == issue.User
}
