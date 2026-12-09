package gitprovider

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

// githubStatusServer fakes the GitHub issue, pull, and reviews endpoints and
// records request counts by endpoint. By default the pull ETag changes on
// every request to simulate unrelated repository pushes churning the pull
// response while the issue ETag stays stable until issueVersion increments.
type githubStatusServer struct {
	mu           sync.Mutex
	issue        map[string]any
	pull         map[string]any
	reviews      []map[string]any
	issueVersion int
	pullRequests int
	// pullETag overrides the per-request pull ETag when non-empty.
	pullETag string
	// requests counts all requests by endpoint; charged counts non-304
	// responses, which are the ones that count against the primary GitHub rate
	// limit.
	requests map[string]int
	charged  map[string]int
	// issueHeaders overrides the default rate-limit headers on issue responses.
	issueHeaders http.Header
	// issueStatus and pullStatus force every request to that endpoint to fail
	// with the given HTTP status when non-zero.
	issueStatus int
	pullStatus  int
}

func newGitHubStatusServer(t *testing.T) (*githubStatusServer, *httptest.Server) {
	t.Helper()

	updatedAt := "2026-11-13T12:00:00Z"
	state := &githubStatusServer{
		issue: map[string]any{
			"updated_at": updatedAt,
			"title":      "Original title",
			"state":      "open",
			"draft":      false,
			"pull_request": map[string]any{
				"merged_at": nil,
			},
			"user": map[string]any{
				"login":      "author",
				"avatar_url": "https://example.com/author.png",
			},
		},
		pull: map[string]any{
			"updated_at":    updatedAt,
			"title":         "Original title",
			"state":         "open",
			"draft":         false,
			"merged":        false,
			"number":        1,
			"additions":     10,
			"deletions":     5,
			"changed_files": 3,
			"commits":       2,
			"head": map[string]any{
				"sha": "abc123",
				"ref": "feature",
			},
			"base": map[string]any{
				"ref": "main",
			},
			"user": map[string]any{
				"login":      "author",
				"avatar_url": "https://example.com/author.png",
			},
		},
		reviews:  []map[string]any{},
		requests: make(map[string]int),
		charged:  make(map[string]int),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()

		resetAt := time.Now().Add(30 * time.Minute)
		resetTimestamp := fmt.Sprint(resetAt.Unix())
		w.Header().Set("X-Ratelimit-Limit", "15000")
		w.Header().Set("X-Ratelimit-Remaining", "14999")
		w.Header().Set("X-Ratelimit-Reset", resetTimestamp)

		assert.Contains(t, []string{"Bearer test-token", "Bearer token-a", "Bearer token-b"}, r.Header.Get("Authorization"))

		var endpoint, etag string
		var body any
		var status int
		switch strings.ToLower(r.URL.Path) {
		case "/api/v3/repos/owner/repo/issues/1", "/api/v3/repos/owner/repo/issues/2", "/api/v3/repos/owner/other/issues/1":
			for name, values := range state.issueHeaders {
				w.Header()[name] = values
			}
			if validator := r.Header.Get("If-None-Match"); validator != "" {
				assert.True(t, strings.HasPrefix(validator, `"issue-`), "issue request must use an issue ETag")
			}
			endpoint = "issue"
			etag = fmt.Sprintf(`"issue-%d"`, state.issueVersion)
			body = state.issue
			status = state.issueStatus
		case "/api/v3/repos/owner/repo/pulls/1", "/api/v3/repos/owner/repo/pulls/2", "/api/v3/repos/owner/other/pulls/1":
			endpoint = "pull"
			state.pullRequests++
			etag = fmt.Sprintf(`"pull-%d"`, state.pullRequests)
			if state.pullETag != "" {
				etag = state.pullETag
			}
			pull := maps.Clone(state.pull)
			if strings.HasSuffix(r.URL.Path, "/2") {
				pull["number"] = 2
			}
			body = pull
			status = state.pullStatus
		case "/api/v3/repos/owner/repo/pulls/1/reviews", "/api/v3/repos/owner/repo/pulls/2/reviews", "/api/v3/repos/owner/other/pulls/1/reviews":
			endpoint = "reviews"
			assert.Equal(t, "100", r.URL.Query().Get("per_page"))
			etag = `"reviews"`
			body = state.reviews
		default:
			t.Errorf("unexpected request: %s", r.URL.String())
			w.WriteHeader(http.StatusNotFound)
			return
		}

		state.requests[endpoint]++
		if status != 0 {
			state.charged[endpoint]++
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"message":%q}`, endpoint+" request error")
			return
		}

		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		state.charged[endpoint]++
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(body))
	}))
	t.Cleanup(srv.Close)
	return state, srv
}

func (s *githubStatusServer) change(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

// lastPullETag returns the ETag sent on the most recent pull response so a
// test can pin pullETag to make the next conditional pull request return 304.
// The caller must hold s.mu.
func (s *githubStatusServer) lastPullETag() string {
	return fmt.Sprintf(`"pull-%d"`, s.pullRequests)
}

// assertRequests checks total and rate-limited request counts by endpoint
// since the previous call, then resets both maps. Pass nil for charged to skip
// the rate-limited count assertion.
func (s *githubStatusServer) assertRequests(t *testing.T, requests, charged map[string]int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()

	assert.Equal(t, requests, s.requests, "requests by endpoint")
	if charged != nil {
		assert.Equal(t, charged, s.charged, "charged requests by endpoint")
	}

	clear(s.requests)
	clear(s.charged)
}

// TestGitHubStatusIssueGate verifies that unchanged issues skip /pulls/N
// requests (consuming zero primary rate limit) and that issue changes trigger
// a fresh pull fetch.
func TestGitHubStatusIssueGate(t *testing.T) {
	t.Parallel()

	state, srv := newGitHubStatusServer(t)
	clock := quartz.NewMock(t)
	clock.Set(time.Date(2026, 11, 13, 12, 1, 0, 0, time.UTC))
	provider, err := New("github", srv.URL+"/api/v3", srv.Client(), WithClock(clock))
	require.NoError(t, err)
	ref := PRRef{Owner: "owner", Repo: "repo", Number: 1}
	fetch := func() *PRStatus {
		t.Helper()
		status, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
		require.NoError(t, err)
		return status
	}

	first := fetch()
	require.Equal(t, &PRStatus{
		Title:           "Original title",
		State:           PRStateOpen,
		HeadSHA:         "abc123",
		HeadBranch:      "feature",
		BaseBranch:      "main",
		PRNumber:        1,
		Commits:         2,
		AuthorLogin:     "author",
		AuthorAvatarURL: "https://example.com/author.png",
		DiffStats: DiffStats{
			Additions:    10,
			Deletions:    5,
			ChangedFiles: 3,
		},
		FetchedAt: clock.Now(),
	}, first)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})

	clock.Advance(2 * time.Minute)
	unchanged := fetch()
	first.FetchedAt = clock.Now()
	require.Equal(t, first, unchanged)
	state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})

	state.change(func() {
		state.issueVersion++
		state.issue["title"] = "Renamed"
		state.issue["updated_at"] = clock.Now().Format(time.RFC3339)
		state.pull["title"] = "Renamed"
		state.pull["updated_at"] = state.issue["updated_at"]
		state.pull["head"] = map[string]any{"sha": "def456", "ref": "new-feature"}
		state.pull["additions"] = 100
		state.pull["commits"] = 20
	})
	changed := fetch()
	assert.Equal(t, "Renamed", changed.Title)
	assert.Equal(t, "def456", changed.HeadSHA)
	assert.Equal(t, "new-feature", changed.HeadBranch)
	assert.Equal(t, int32(100), changed.DiffStats.Additions)
	assert.Equal(t, int32(20), changed.Commits)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1})

	require.Equal(t, changed, fetch())
	state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})
}

// TestGitHubStatusPullOnlyChange verifies that changes visible only on
// /pulls/N are picked up once githubPullRequestMaxAge elapses, and that a 304
// pull re-check starts a new window without counting against the rate limit.
func TestGitHubStatusPullOnlyChange(t *testing.T) {
	t.Parallel()

	state, srv := newGitHubStatusServer(t)
	clock := quartz.NewMock(t)
	clock.Set(time.Date(2026, 11, 13, 12, 1, 0, 0, time.UTC))
	provider, err := New("github", srv.URL+"/api/v3", srv.Client(), WithClock(clock))
	require.NoError(t, err)
	ref := PRRef{Owner: "owner", Repo: "repo", Number: 1}
	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})

	state.change(func() {
		state.pull["additions"] = 200
		state.pull["base"] = map[string]any{"ref": "new-base"}
	})
	clock.Advance(59 * time.Minute)
	before, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	assert.Equal(t, int32(10), before.DiffStats.Additions)
	state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})

	clock.Advance(time.Minute)
	after, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	assert.Equal(t, int32(200), after.DiffStats.Additions)
	assert.Equal(t, "new-base", after.BaseBranch)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"pull": 1})

	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})

	// Pin the pull ETag to verify that a 304 on the hourly re-check refreshes
	// the window without counting against the primary rate limit.
	state.change(func() { state.pullETag = state.lastPullETag() })
	clock.Advance(time.Hour)
	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{})

	clock.Advance(59 * time.Minute)
	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})
}

// TestGitHubStatusMergedPullDoesNotExpire verifies that a merged pull snapshot
// skips the hourly pull re-check while its issue is unchanged, but still
// refreshes if the issue itself changes.
func TestGitHubStatusMergedPullDoesNotExpire(t *testing.T) {
	t.Parallel()

	state, srv := newGitHubStatusServer(t)
	state.change(func() {
		state.issue["state"] = "closed"
		state.issue["pull_request"] = map[string]any{"merged_at": "2026-11-13T12:00:00Z"}
		state.pull["state"] = "closed"
		state.pull["merged"] = true
	})

	clock := quartz.NewMock(t)
	clock.Set(time.Date(2026, 11, 13, 12, 1, 0, 0, time.UTC))
	provider, err := New("github", srv.URL+"/api/v3", srv.Client(), WithClock(clock))
	require.NoError(t, err)
	ref := PRRef{Owner: "owner", Repo: "repo", Number: 1}

	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, nil)

	clock.Advance(2 * githubPullRequestMaxAge)
	status, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	assert.Equal(t, PRStateMerged, status.State)
	state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})

	state.change(func() {
		state.issueVersion++
		state.issue["title"] = "Renamed"
		state.pull["title"] = "Renamed"
	})
	status, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", status.Title)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, nil)
}

// TestGitHubStatusEndpointLag verifies that when /issues/N reflects a change
// before /pulls/N catches up, the snapshot is not trusted until both endpoints
// agree, so subsequent 304 issue responses cannot hide the lagging pull update.
func TestGitHubStatusEndpointLag(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// issue overrides the fields that change on /issues/N before /pulls/N
		// catches up.
		issue map[string]any
		// lagWithNotModified pins the pull ETag so the lagging pull returns 304.
		lagWithNotModified      bool
		cold                    bool
		initialCharges          map[string]int
		unchangedCharges        map[string]int
		merged                  bool
		authorLogin             string
		authorAvatarURL         string
		pullChangesWhileLagging bool
	}{
		{
			name:             "Timestamp",
			issue:            map[string]any{"updated_at": "2026-11-13T12:01:00Z"},
			initialCharges:   map[string]int{"issue": 1, "pull": 1},
			unchangedCharges: map[string]int{"pull": 1},
		},
		{
			name:               "TimestampNotModified",
			issue:              map[string]any{"updated_at": "2026-11-13T12:01:00Z"},
			lagWithNotModified: true,
			initialCharges:     map[string]int{"issue": 1},
			unchangedCharges:   map[string]int{},
		},
		{
			name:                    "ColdDisagreement",
			issue:                   map[string]any{"user": map[string]any{"login": "author", "avatar_url": "https://example.com/new.png"}},
			lagWithNotModified:      true,
			cold:                    true,
			initialCharges:          map[string]int{"issue": 1, "pull": 1, "reviews": 1},
			unchangedCharges:        map[string]int{},
			authorAvatarURL:         "https://example.com/new.png",
			pullChangesWhileLagging: true,
		},
		{
			name:             "Title",
			issue:            map[string]any{"title": "Renamed"},
			initialCharges:   map[string]int{"issue": 1, "pull": 1},
			unchangedCharges: map[string]int{"pull": 1},
		},
		{
			name:             "State",
			issue:            map[string]any{"state": "closed"},
			initialCharges:   map[string]int{"issue": 1, "pull": 1},
			unchangedCharges: map[string]int{"pull": 1},
		},
		{
			name:             "Draft",
			issue:            map[string]any{"draft": true},
			initialCharges:   map[string]int{"issue": 1, "pull": 1},
			unchangedCharges: map[string]int{"pull": 1},
		},
		{
			name:             "Merged",
			issue:            map[string]any{"pull_request": map[string]any{"merged_at": "2026-11-13T12:01:00Z"}},
			initialCharges:   map[string]int{"issue": 1, "pull": 1},
			unchangedCharges: map[string]int{"pull": 1},
			merged:           true,
		},
		{
			name:             "AuthorLogin",
			issue:            map[string]any{"user": map[string]any{"login": "new-author", "avatar_url": "https://example.com/author.png"}},
			initialCharges:   map[string]int{"issue": 1, "pull": 1},
			unchangedCharges: map[string]int{"pull": 1},
			authorLogin:      "new-author",
		},
		{
			name:             "AuthorAvatarURL",
			issue:            map[string]any{"user": map[string]any{"login": "author", "avatar_url": "https://example.com/new.png"}},
			initialCharges:   map[string]int{"issue": 1, "pull": 1},
			unchangedCharges: map[string]int{"pull": 1},
			authorAvatarURL:  "https://example.com/new.png",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, srv := newGitHubStatusServer(t)
			provider, err := New("github", srv.URL+"/api/v3", srv.Client())
			require.NoError(t, err)
			ref := PRRef{Owner: "owner", Repo: "repo", Number: 1}
			if !tc.cold {
				_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
				require.NoError(t, err)
				state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})
			}

			state.change(func() {
				state.issueVersion++
				for key, value := range tc.issue {
					state.issue[key] = value
				}
				if tc.lagWithNotModified {
					state.pullETag = state.lastPullETag()
				}
			})
			_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, tc.initialCharges)

			// Even with an unchanged issue and a 304 pull, the pull must be
			// queried again while the cached snapshot still disagrees.
			_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, tc.unchangedCharges)

			if tc.pullChangesWhileLagging {
				state.change(func() {
					state.pull["additions"] = 40
					state.pullETag = `"updated-pull"`
				})
				latest, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
				require.NoError(t, err)
				assert.Equal(t, int32(40), latest.DiffStats.Additions)
				assert.Equal(t, "Original title", latest.Title)
				assert.Equal(t, "https://example.com/author.png", latest.AuthorAvatarURL)
				state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"pull": 1})
			}

			state.change(func() {
				state.pullETag = ""
				state.pull["updated_at"] = state.issue["updated_at"]
				state.pull["title"] = state.issue["title"]
				state.pull["state"] = state.issue["state"]
				state.pull["draft"] = state.issue["draft"]
				state.pull["user"] = state.issue["user"]
				state.pull["merged"] = tc.merged
				state.pull["additions"] = 200
			})
			after, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			assert.Equal(t, int32(200), after.DiffStats.Additions)
			if tc.authorLogin != "" {
				assert.Equal(t, tc.authorLogin, after.AuthorLogin)
			}
			if tc.authorAvatarURL != "" {
				assert.Equal(t, tc.authorAvatarURL, after.AuthorAvatarURL)
			}
			state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"pull": 1})

			// Once the pull catches up and agrees with the issue, unchanged
			// issues skip /pulls/N again.
			_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})
		})
	}
}

// TestGitHubStatusTokenIsolationAndEviction verifies that cached snapshots
// drop large unprojected fields, isolate entries by token, and fall back to
// full fetches after LRU eviction.
func TestGitHubStatusTokenIsolationAndEviction(t *testing.T) {
	t.Parallel()

	state, srv := newGitHubStatusServer(t)
	// Attach oversized bodies and embedded repo metadata to verify the cached
	// snapshot projection excludes them.
	state.change(func() {
		state.issue["body"] = strings.Repeat("description", 5_000)
		state.pull["body"] = state.issue["body"]
		state.pull["head"] = map[string]any{
			"sha":  "abc123",
			"ref":  "feature",
			"repo": map[string]any{"description": state.issue["body"]},
		}
	})
	provider, err := New("github", srv.URL+"/api/v3", srv.Client())
	require.NoError(t, err)
	github, ok := provider.(*githubProvider)
	require.True(t, ok)
	// Size the cache to hold one lookup's snapshot and reviews entries so a
	// second token's lookup evicts both.
	github.cache = newResponseCache(2)
	ref := PRRef{Owner: "owner", Repo: "repo", Number: 1}
	first, err := provider.FetchPullRequestStatus(t.Context(), "token-a", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})
	github.cache.mu.Lock()
	for _, element := range github.cache.entries {
		assert.Less(t, len(cachedEntry(element).body), 1_024, "descriptions and repositories must not be retained")
	}
	github.cache.mu.Unlock()

	_, err = provider.FetchPullRequestStatus(t.Context(), "token-a", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})

	state.change(func() {
		state.pull["head"] = map[string]any{"sha": "private-sha", "ref": "private-branch"}
	})
	second, err := provider.FetchPullRequestStatus(t.Context(), "token-b", ref)
	require.NoError(t, err)
	assert.NotEqual(t, first.HeadSHA, second.HeadSHA)
	assert.Equal(t, "private-sha", second.HeadSHA)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})

	// token-b's lookup evicted token-a's entries, so every request returns 200.
	state.change(func() {
		state.pull["head"] = map[string]any{"sha": "abc123", "ref": "feature"}
	})
	third, err := provider.FetchPullRequestStatus(t.Context(), "token-a", ref)
	require.NoError(t, err)
	assert.Equal(t, first.HeadSHA, third.HeadSHA)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})
}

// TestGitHubStatusIssueRejectionFallback verifies that when /issues/N returns
// 403, 404, or 410 for a readable PR, the provider skips /issues/N across the
// whole repository (case-insensitively) for githubIssueRejectionTTL while
// continuing to serve fresh pull updates, and resumes issue checks after expiry.
func TestGitHubStatusIssueRejectionFallback(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		status     int
		repository string
	}{
		{name: "Forbidden", status: http.StatusForbidden, repository: "owner/repo"},
		{name: "NotFound", status: http.StatusNotFound, repository: "owner/repo"},
		{name: "Gone", status: http.StatusGone, repository: "owner/repo"},
		{name: "MixedCaseOrigin", status: http.StatusForbidden, repository: "Owner/Repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, srv := newGitHubStatusServer(t)
			state.change(func() {
				state.issueStatus = tc.status
				state.pullETag = `"unchanged-pull"`
				state.reviews = []map[string]any{{
					"id":    1,
					"state": "APPROVED",
					"user":  map[string]any{"login": "reviewer"},
				}}
			})
			clock := quartz.NewMock(t)
			clock.Set(time.Date(2026, 11, 13, 12, 1, 0, 0, time.UTC))
			provider, err := New("github", srv.URL+"/api/v3", srv.Client(), WithClock(clock))
			require.NoError(t, err)
			host := strings.TrimPrefix(srv.URL, "http://")
			origin := fmt.Sprintf("ssh://git@%s/%s.git", host, tc.repository)
			owner, repo, _, ok := provider.ParseRepositoryOrigin(origin)
			require.True(t, ok)
			ref := PRRef{Owner: owner, Repo: repo, Number: 1}

			first, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			assert.Equal(t, "Original title", first.Title)
			assert.True(t, first.Approved)
			assert.Equal(t, int32(1), first.ReviewerCount)
			state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})

			clock.Advance(59 * time.Minute)
			second, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			first.FetchedAt = clock.Now()
			require.Equal(t, first, second)
			state.assertRequests(t, map[string]int{"pull": 1, "reviews": 1}, map[string]int{})

			state.change(func() {
				state.pull["head"] = map[string]any{"sha": "updated-head", "ref": "feature"}
				state.pull["additions"] = 20
				state.pullETag = `"updated-pull"`
				state.pull["updated_at"] = clock.Now().Format(time.RFC3339)
				state.issue["updated_at"] = state.pull["updated_at"]
				state.issueVersion++
			})
			changed, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			assert.Equal(t, "updated-head", changed.HeadSHA)
			assert.Equal(t, int32(20), changed.DiffStats.Additions)
			state.assertRequests(t, map[string]int{"pull": 1, "reviews": 1}, map[string]int{"pull": 1})

			// Another PR in the same repository shares the rejection marker.
			otherRef := PRRef{Owner: "owner", Repo: "repo", Number: 2}
			otherPR, err := provider.FetchPullRequestStatus(t.Context(), "test-token", otherRef)
			require.NoError(t, err)
			assert.Equal(t, 2, otherPR.PRNumber)
			state.assertRequests(t, map[string]int{"pull": 1, "reviews": 1}, map[string]int{"pull": 1, "reviews": 1})

			// After githubIssueRejectionTTL, issue access is checked again.
			state.change(func() { state.issueStatus = 0 })
			clock.Advance(time.Minute)
			_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1})

			_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
			require.NoError(t, err)
			state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})
		})
	}
}

// TestGitHubStatusIssueRejectionIsolationAndEviction verifies that issue
// rejection markers are scoped per token and evicted alongside responses under
// the shared cache entry limit.
func TestGitHubStatusIssueRejectionIsolationAndEviction(t *testing.T) {
	t.Parallel()

	state, srv := newGitHubStatusServer(t)
	state.change(func() {
		state.issueStatus = http.StatusForbidden
		state.pullETag = `"unchanged-pull"`
	})
	provider, err := New("github", srv.URL+"/api/v3", srv.Client())
	require.NoError(t, err)
	github, ok := provider.(*githubProvider)
	require.True(t, ok)
	// Capacity 6 holds two lookups that each store a rejection marker, a
	// snapshot, and reviews, so two later lookups evict token-a's entries.
	github.cache = newResponseCache(6)
	ref := PRRef{Owner: "owner", Repo: "repo", Number: 1}
	_, err = provider.FetchPullRequestStatus(t.Context(), "token-a", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})

	state.change(func() { state.issueStatus = 0 })
	_, err = provider.FetchPullRequestStatus(t.Context(), "token-b", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})

	state.change(func() { state.issueStatus = http.StatusForbidden })
	_, err = provider.FetchPullRequestStatus(t.Context(), "token-a", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"pull": 1, "reviews": 1}, map[string]int{})

	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	otherRepoRef := PRRef{Owner: "owner", Repo: "other", Number: 1}
	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", otherRepoRef)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 2, "pull": 2, "reviews": 2}, map[string]int{"issue": 2, "pull": 2, "reviews": 2})

	_, err = provider.FetchPullRequestStatus(t.Context(), "token-a", ref)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})
}

// TestGitHubStatusIssueErrors verifies that rate limits, auth failures, and
// transport errors on /issues/N surface directly to the caller instead of
// falling back to /pulls/N or recording a rejection marker.
func TestGitHubStatusIssueErrors(t *testing.T) {
	t.Parallel()

	transportErr := xerrors.New("issue transport error")

	// The fake server sets a positive X-Ratelimit-Remaining alongside
	// X-Ratelimit-Reset; a reset header alone must not classify a failure as a
	// rate limit.
	for _, tc := range []struct {
		name           string
		status         int
		headers        http.Header
		rateLimited    bool
		transportError bool
	}{
		{
			name:   "RetryAfter",
			status: http.StatusForbidden,
			headers: http.Header{
				"Retry-After": {"60"},
			},
			rateLimited: true,
		},
		{
			name:   "TooManyRequestsWithoutRetryTime",
			status: http.StatusTooManyRequests,
		},
		{
			name:   "Unauthorized",
			status: http.StatusUnauthorized,
		},
		{
			name:           "Transport",
			transportError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, srv := newGitHubStatusServer(t)
			state.change(func() {
				state.issueStatus = tc.status
				state.issueHeaders = tc.headers
			})
			client := srv.Client()
			if tc.transportError {
				transport := client.Transport
				client.Transport = testutil.RoundTripperFunc(func(req *http.Request) (*http.Response, error) {
					if strings.Contains(req.URL.Path, "/issues/") {
						return nil, transportErr
					}
					return transport.RoundTrip(req)
				})
			}
			provider, err := New("github", srv.URL+"/api/v3", client)
			require.NoError(t, err)

			ref := PRRef{Owner: "owner", Repo: "repo", Number: 1}
			for range 2 {
				_, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
				require.Error(t, err)
				switch {
				case tc.rateLimited:
					var limit *RateLimitError
					require.ErrorAs(t, err, &limit)
				case tc.status == http.StatusTooManyRequests:
					var rejected RejectedError
					require.ErrorAs(t, err, &rejected)
				case tc.transportError:
					require.ErrorIs(t, err, transportErr)
				default:
					require.ErrorContains(t, err, fmt.Sprint(tc.status))
				}
			}

			if tc.transportError {
				state.assertRequests(t, map[string]int{}, nil)
			} else {
				state.assertRequests(t, map[string]int{"issue": 2}, nil)
			}
		})
	}
}

// TestGitHubStatusMissingPull verifies that a 404 on both /issues/N and
// /pulls/N returns the pull error without recording a repository rejection
// marker that would disable issue checks for other PRs in the same repository.
func TestGitHubStatusMissingPull(t *testing.T) {
	t.Parallel()

	state, srv := newGitHubStatusServer(t)
	provider, err := New("github", srv.URL+"/api/v3", srv.Client())
	require.NoError(t, err)

	healthyRef := PRRef{Owner: "owner", Repo: "repo", Number: 1}
	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", healthyRef)
	require.NoError(t, err)
	state.assertRequests(t, map[string]int{"issue": 1, "pull": 1, "reviews": 1}, map[string]int{"issue": 1, "pull": 1, "reviews": 1})

	state.change(func() {
		state.issueStatus = http.StatusNotFound
		state.pullStatus = http.StatusNotFound
	})
	missingRef := PRRef{Owner: "owner", Repo: "repo", Number: 2}
	for range 2 {
		_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", missingRef)
		require.EqualError(t, err, `github request failed with status 404: {"message":"pull request error"}`)
		state.assertRequests(t, map[string]int{"issue": 1, "pull": 1}, map[string]int{"issue": 1, "pull": 1})
	}

	state.change(func() {
		state.issueStatus = 0
		state.pullStatus = 0
	})
	status, err := provider.FetchPullRequestStatus(t.Context(), "test-token", healthyRef)
	require.NoError(t, err)
	assert.Equal(t, 1, status.PRNumber)
	state.assertRequests(t, map[string]int{"issue": 1, "reviews": 1}, map[string]int{})
}

// TestGitHubStatusRequestFailure verifies that a failed /pulls/N request after
// an issue change does not overwrite the cached issue ETag, so the next lookup
// retries the pull instead of seeing a 304 issue response and serving stale
// data.
func TestGitHubStatusRequestFailure(t *testing.T) {
	t.Parallel()

	state, srv := newGitHubStatusServer(t)
	provider, err := New("github", srv.URL+"/api/v3", srv.Client())
	require.NoError(t, err)
	ref := PRRef{Owner: "owner", Repo: "repo", Number: 1}
	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)

	state.change(func() {
		state.issueVersion++
		state.issue["title"] = "Renamed"
		state.pull["title"] = "Renamed"
		state.pullStatus = http.StatusInternalServerError
	})
	_, err = provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.ErrorContains(t, err, "500")

	state.change(func() { state.pullStatus = 0 })
	after, err := provider.FetchPullRequestStatus(t.Context(), "test-token", ref)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", after.Title)
}
