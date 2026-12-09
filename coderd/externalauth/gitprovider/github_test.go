package gitprovider_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/externalauth/gitprovider"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestGitHubParseRepositoryOrigin(t *testing.T) {
	t.Parallel()
	gp, err := gitprovider.New("github", "", nil)
	require.NoError(t, err)
	require.NotNil(t, gp)

	tests := []struct {
		name             string
		raw              string
		expectOK         bool
		expectOwner      string
		expectRepo       string
		expectNormalized string
	}{
		{
			name:             "HTTPS URL",
			raw:              "https://github.com/coder/coder",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://github.com/coder/coder",
		},
		{
			name:             "HTTPS URL with .git",
			raw:              "https://github.com/coder/coder.git",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://github.com/coder/coder",
		},
		{
			name:             "HTTPS URL with trailing slash",
			raw:              "https://github.com/coder/coder/",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://github.com/coder/coder",
		},
		{
			name:             "SSH URL",
			raw:              "git@github.com:coder/coder.git",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://github.com/coder/coder",
		},
		{
			name:             "SSH URL without .git",
			raw:              "git@github.com:coder/coder",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://github.com/coder/coder",
		},
		{
			name:             "SSH URL with ssh:// prefix",
			raw:              "ssh://git@github.com/coder/coder.git",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://github.com/coder/coder",
		},
		{
			name:     "GitLab URL does not match",
			raw:      "https://gitlab.com/coder/coder",
			expectOK: false,
		},
		{
			name:     "Empty string",
			raw:      "",
			expectOK: false,
		},
		{
			name:     "Not a URL",
			raw:      "not-a-url",
			expectOK: false,
		},
		{
			name:             "Hyphenated owner and repo",
			raw:              "https://github.com/my-org/my-repo.git",
			expectOK:         true,
			expectOwner:      "my-org",
			expectRepo:       "my-repo",
			expectNormalized: "https://github.com/my-org/my-repo",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			owner, repo, normalized, ok := gp.ParseRepositoryOrigin(tt.raw)
			assert.Equal(t, tt.expectOK, ok)
			if tt.expectOK {
				assert.Equal(t, tt.expectOwner, owner)
				assert.Equal(t, tt.expectRepo, repo)
				assert.Equal(t, tt.expectNormalized, normalized)
			}
		})
	}
}

func TestGitHubParsePullRequestURL(t *testing.T) {
	t.Parallel()
	gp, err := gitprovider.New("github", "", nil)
	require.NoError(t, err)
	require.NotNil(t, gp)

	tests := []struct {
		name         string
		raw          string
		expectOK     bool
		expectOwner  string
		expectRepo   string
		expectNumber int
	}{
		{
			name:         "Standard PR URL",
			raw:          "https://github.com/coder/coder/pull/123",
			expectOK:     true,
			expectOwner:  "coder",
			expectRepo:   "coder",
			expectNumber: 123,
		},
		{
			name:         "PR URL with query string",
			raw:          "https://github.com/coder/coder/pull/456?diff=split",
			expectOK:     true,
			expectOwner:  "coder",
			expectRepo:   "coder",
			expectNumber: 456,
		},
		{
			name:         "PR URL with fragment",
			raw:          "https://github.com/coder/coder/pull/789#discussion",
			expectOK:     true,
			expectOwner:  "coder",
			expectRepo:   "coder",
			expectNumber: 789,
		},
		{
			name:     "Not a PR URL",
			raw:      "https://github.com/coder/coder",
			expectOK: false,
		},
		{
			name:     "Issue URL (not PR)",
			raw:      "https://github.com/coder/coder/issues/123",
			expectOK: false,
		},
		{
			name:     "GitLab MR URL",
			raw:      "https://gitlab.com/coder/coder/-/merge_requests/123",
			expectOK: false,
		},
		{
			name:     "Empty string",
			raw:      "",
			expectOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ref, ok := gp.ParsePullRequestURL(tt.raw)
			assert.Equal(t, tt.expectOK, ok)
			if tt.expectOK {
				assert.Equal(t, tt.expectOwner, ref.Owner)
				assert.Equal(t, tt.expectRepo, ref.Repo)
				assert.Equal(t, tt.expectNumber, ref.Number)
			}
		})
	}
}

func TestGitHubNormalizePullRequestURL(t *testing.T) {
	t.Parallel()
	gp, err := gitprovider.New("github", "", nil)
	require.NoError(t, err)
	require.NotNil(t, gp)

	tests := []struct {
		name     string
		raw      string
		expected string
	}{
		{
			name:     "Already normalized",
			raw:      "https://github.com/coder/coder/pull/123",
			expected: "https://github.com/coder/coder/pull/123",
		},
		{
			name:     "With trailing punctuation",
			raw:      "https://github.com/coder/coder/pull/123).",
			expected: "https://github.com/coder/coder/pull/123",
		},
		{
			name:     "With query string",
			raw:      "https://github.com/coder/coder/pull/123?diff=split",
			expected: "https://github.com/coder/coder/pull/123",
		},
		{
			name:     "With whitespace",
			raw:      "  https://github.com/coder/coder/pull/123  ",
			expected: "https://github.com/coder/coder/pull/123",
		},
		{
			name:     "Not a PR URL",
			raw:      "https://example.com",
			expected: "",
		},
		{
			name:     "Empty string",
			raw:      "",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := gp.NormalizePullRequestURL(tt.raw)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGitHubBuildBranchURL(t *testing.T) {
	t.Parallel()
	gp, err := gitprovider.New("github", "", nil)
	require.NoError(t, err)
	require.NotNil(t, gp)

	tests := []struct {
		name     string
		owner    string
		repo     string
		branch   string
		expected string
	}{
		{
			name:     "Simple branch",
			owner:    "coder",
			repo:     "coder",
			branch:   "main",
			expected: "https://github.com/coder/coder/tree/main",
		},
		{
			name:     "Branch with slash",
			owner:    "coder",
			repo:     "coder",
			branch:   "feat/new-thing",
			expected: "https://github.com/coder/coder/tree/feat/new-thing",
		},
		{
			name:     "Empty owner",
			owner:    "",
			repo:     "coder",
			branch:   "main",
			expected: "",
		},
		{
			name:     "Empty repo",
			owner:    "coder",
			repo:     "",
			branch:   "main",
			expected: "",
		},
		{
			name:     "Empty branch",
			owner:    "coder",
			repo:     "coder",
			branch:   "",
			expected: "",
		},
		{
			name:     "Branch with slashes",
			owner:    "my-org",
			repo:     "my-repo",
			branch:   "feat/new-thing",
			expected: "https://github.com/my-org/my-repo/tree/feat/new-thing",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := gp.BuildBranchURL(tt.owner, tt.repo, tt.branch)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGitHubBuildPullRequestURL(t *testing.T) {
	t.Parallel()
	gp, err := gitprovider.New("github", "", nil)
	require.NoError(t, err)
	require.NotNil(t, gp)

	tests := []struct {
		name     string
		ref      gitprovider.PRRef
		expected string
	}{
		{
			name:     "Valid PR ref",
			ref:      gitprovider.PRRef{Owner: "coder", Repo: "coder", Number: 123},
			expected: "https://github.com/coder/coder/pull/123",
		},
		{
			name:     "Empty owner",
			ref:      gitprovider.PRRef{Owner: "", Repo: "coder", Number: 123},
			expected: "",
		},
		{
			name:     "Empty repo",
			ref:      gitprovider.PRRef{Owner: "coder", Repo: "", Number: 123},
			expected: "",
		},
		{
			name:     "Zero number",
			ref:      gitprovider.PRRef{Owner: "coder", Repo: "coder", Number: 0},
			expected: "",
		},
		{
			name:     "Negative number",
			ref:      gitprovider.PRRef{Owner: "coder", Repo: "coder", Number: -1},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := gp.BuildPullRequestURL(tt.ref)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGitHubEnterpriseURLs(t *testing.T) {
	t.Parallel()
	gp, err := gitprovider.New("github", "https://ghes.corp.com/api/v3", nil)
	require.NoError(t, err)
	require.NotNil(t, gp)

	t.Run("ParseRepositoryOrigin HTTPS", func(t *testing.T) {
		t.Parallel()
		owner, repo, normalized, ok := gp.ParseRepositoryOrigin("https://ghes.corp.com/org/repo.git")
		assert.True(t, ok)
		assert.Equal(t, "org", owner)
		assert.Equal(t, "repo", repo)
		assert.Equal(t, "https://ghes.corp.com/org/repo", normalized)
	})

	t.Run("ParseRepositoryOrigin SSH", func(t *testing.T) {
		t.Parallel()
		owner, repo, normalized, ok := gp.ParseRepositoryOrigin("git@ghes.corp.com:org/repo.git")
		assert.True(t, ok)
		assert.Equal(t, "org", owner)
		assert.Equal(t, "repo", repo)
		assert.Equal(t, "https://ghes.corp.com/org/repo", normalized)
	})

	t.Run("ParsePullRequestURL", func(t *testing.T) {
		t.Parallel()
		ref, ok := gp.ParsePullRequestURL("https://ghes.corp.com/org/repo/pull/42")
		assert.True(t, ok)
		assert.Equal(t, "org", ref.Owner)
		assert.Equal(t, "repo", ref.Repo)
		assert.Equal(t, 42, ref.Number)
	})

	t.Run("NormalizePullRequestURL", func(t *testing.T) {
		t.Parallel()
		result := gp.NormalizePullRequestURL("https://ghes.corp.com/org/repo/pull/42?x=y")
		assert.Equal(t, "https://ghes.corp.com/org/repo/pull/42", result)
	})

	t.Run("BuildBranchURL", func(t *testing.T) {
		t.Parallel()
		result := gp.BuildBranchURL("org", "repo", "main")
		assert.Equal(t, "https://ghes.corp.com/org/repo/tree/main", result)
	})

	t.Run("BuildPullRequestURL", func(t *testing.T) {
		t.Parallel()
		result := gp.BuildPullRequestURL(gitprovider.PRRef{Owner: "org", Repo: "repo", Number: 42})
		assert.Equal(t, "https://ghes.corp.com/org/repo/pull/42", result)
	})

	t.Run("github.com URLs do not match GHE instance", func(t *testing.T) {
		t.Parallel()
		_, _, _, ok := gp.ParseRepositoryOrigin("https://github.com/coder/coder")
		assert.False(t, ok, "github.com HTTPS URL should not match GHE instance")

		_, _, _, ok = gp.ParseRepositoryOrigin("git@github.com:coder/coder.git")
		assert.False(t, ok, "github.com SSH URL should not match GHE instance")

		_, ok = gp.ParsePullRequestURL("https://github.com/coder/coder/pull/123")
		assert.False(t, ok, "github.com PR URL should not match GHE instance")
	})
}

func TestNewUnsupportedProvider(t *testing.T) {
	t.Parallel()
	gp, err := gitprovider.New("unsupported", "", nil)
	require.NoError(t, err)
	assert.Nil(t, gp, "unsupported provider type should return nil")
}

func TestGitHubRatelimit_Wait(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		status    int
		remaining string
		reset     time.Duration
		header    http.Header
		body      string
		retryWait time.Duration
		estimated bool
	}{
		{
			name:      "403RetryAfter",
			status:    http.StatusForbidden,
			remaining: "4999",
			reset:     time.Hour,
			header:    http.Header{"Retry-After": {"60"}},
			body:      `{"message": "Forbidden"}`,
			retryWait: 60 * time.Second,
		},
		{
			name:      "403RetryAfterExhausted",
			status:    http.StatusForbidden,
			remaining: "0",
			reset:     time.Hour,
			header:    http.Header{"Retry-After": {"60"}},
			retryWait: 60 * time.Second,
		},
		{
			name:      "403PrimaryQuotaExhausted",
			status:    http.StatusForbidden,
			remaining: "0",
			reset:     90 * time.Second,
			retryWait: 90 * time.Second,
		},
		{
			name:      "403RetryAfterZeroExhausted",
			status:    http.StatusForbidden,
			remaining: "0",
			reset:     time.Hour,
			header:    http.Header{"Retry-After": {"0"}},
			retryWait: time.Hour,
		},
		{
			name:      "403SecondaryLimitBody",
			status:    http.StatusForbidden,
			remaining: "4999",
			reset:     time.Hour,
			body:      `{"message": "You have exceeded a secondary rate limit."}`,
			retryWait: time.Minute,
			estimated: true,
		},
		{
			name:      "429RequestsRemaining",
			status:    http.StatusTooManyRequests,
			remaining: "4000",
			reset:     50 * time.Minute,
			body:      `{"message": "You have exceeded a secondary rate limit."}`,
			retryWait: time.Minute,
			estimated: true,
		},
		{
			name:      "429RetryAfterSeconds",
			status:    http.StatusTooManyRequests,
			header:    http.Header{"Retry-After": {"120"}},
			body:      `{"message": "secondary rate limit"}`,
			retryWait: 120 * time.Second,
		},
		{
			name:      "429RetryAfterDate",
			status:    http.StatusTooManyRequests,
			remaining: "4000",
			reset:     50 * time.Minute,
			header:    http.Header{"Retry-After": {"Wed, 21 Oct 2026 07:28:00 GMT"}},
			retryWait: time.Minute,
			estimated: true,
		},
		{
			name:      "429MalformedRetryAfter",
			status:    http.StatusTooManyRequests,
			header:    http.Header{"Retry-After": {"not-a-number"}},
			retryWait: time.Minute,
			estimated: true,
		},
		{
			name:      "403ExhaustedWithoutReset",
			status:    http.StatusForbidden,
			remaining: "0",
			retryWait: time.Minute,
			estimated: true,
		},
		{
			name:      "429NoHeaders",
			status:    http.StatusTooManyRequests,
			retryWait: time.Minute,
			estimated: true,
		},
		{
			name:      "403ResetPassed",
			status:    http.StatusForbidden,
			remaining: "0",
			reset:     -2 * time.Second,
			body:      `{"message": "API rate limit exceeded"}`,
			retryWait: time.Minute,
			estimated: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mClock := quartz.NewMock(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tc.header {
					w.Header()[k] = v
				}
				if tc.remaining != "" {
					w.Header().Set("X-Ratelimit-Remaining", tc.remaining)
				}
				if tc.reset != 0 {
					w.Header().Set("X-Ratelimit-Reset", fmt.Sprintf("%d", mClock.Now().Add(tc.reset).Unix()))
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client(), gitprovider.WithClock(mClock))
			require.NoError(t, err)

			_, err = gp.FetchPullRequestStatus(
				t.Context(),
				"test-token",
				gitprovider.PRRef{Owner: "org", Repo: "repo", Number: 1},
			)
			rlErr, ok := errors.AsType[*gitprovider.RateLimitError](err)
			require.True(t, ok, "error should be *RateLimitError, got: %v", err)
			require.Equal(t, mClock.Now().Add(tc.retryWait+gitprovider.RateLimitPadding), rlErr.RetryAfter)
			require.Equal(t, tc.estimated, rlErr.Estimated)
		})
	}
}

func TestGitHubRatelimit_TruncatedBody(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded`))
	}))
	defer srv.Close()

	gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
	require.NoError(t, err)

	_, err = gp.FetchPullRequestStatus(
		t.Context(),
		"test-token",
		gitprovider.PRRef{Owner: "org", Repo: "repo", Number: 1},
	)
	_, ok := errors.AsType[*gitprovider.RateLimitError](err)
	require.True(t, ok, "error should be *RateLimitError, got: %v", err)
}

func TestGitHubRatelimit_403NormalError(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"CompleteBody", "TruncatedBody"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Ratelimit-Remaining", "4999")
				w.Header().Set("X-Ratelimit-Reset", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
				if name == "TruncatedBody" {
					w.Header().Set("Content-Length", "1000")
				}
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message": "Bad credentials"}`))
			}))
			t.Cleanup(srv.Close)
			gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
			require.NoError(t, err)

			_, err = gp.FetchPullRequestStatus(t.Context(), "bad-token", gitprovider.PRRef{Owner: "org", Repo: "repo", Number: 1})
			require.ErrorContains(t, err, "403")
			var rlErr *gitprovider.RateLimitError
			require.NotErrorAs(t, err, &rlErr)
			if name == "TruncatedBody" {
				assert.NotContains(t, err.Error(), "Bad credentials")
			} else {
				assert.Contains(t, err.Error(), "Bad credentials")
			}
		})
	}
}

func TestGitHubFetchPullRequestDiff(t *testing.T) {
	t.Parallel()

	const smallDiff = "diff --git a/file.go b/file.go\n--- a/file.go\n+++ b/file.go\n@@ -1 +1 @@\n-old\n+new\n"

	for _, tt := range []struct {
		name, before, after string
		afterStatus         int
		wantSHA             string
		size                int
		rateLimitAt         int32
	}{
		{"Stable", testPullSnapshot, testPullSnapshot, http.StatusOK, testHeadSHA, 0, 0},
		{"NotModified", testPullSnapshot, "", http.StatusNotModified, testHeadSHA, 0, 0},
		{"HeadChanged", testPullSnapshot, strings.ReplaceAll(testPullSnapshot, testHeadSHA, testBaseSHA), http.StatusOK, "", 0, 0},
		{"BaseChanged", testPullSnapshot, strings.ReplaceAll(testPullSnapshot, testBaseSHA, testHeadSHA), http.StatusOK, "", 0, 0},
		{"MissingHeadSHA", `{"base":{"sha":"` + testBaseSHA + `"}}`, `{"base":{"sha":"` + testBaseSHA + `"}}`, http.StatusOK, "", 0, 0},
		{"InvalidHeadSHA", strings.ReplaceAll(testPullSnapshot, testHeadSHA, "main"), strings.ReplaceAll(testPullSnapshot, testHeadSHA, "main"), http.StatusOK, "", 0, 0},
		{"InvalidBaseSHA", strings.ReplaceAll(testPullSnapshot, testBaseSHA, "main"), strings.ReplaceAll(testPullSnapshot, testBaseSHA, "main"), http.StatusOK, "", 0, 0},
		{"PostReadFailed", testPullSnapshot, "", http.StatusServiceUnavailable, "", 0, 0},
		{"MalformedPostRead", testPullSnapshot, strings.Replace(testPullSnapshot, `"sha":"`+testHeadSHA+`"`, `"sha":"`+testHeadSHA+`","sha":123`, 1), http.StatusOK, "", 0, 0},
		{"ExactlyMaxSize", testPullSnapshot, testPullSnapshot, http.StatusOK, testHeadSHA, gitprovider.MaxDiffSize, 0},
		{"TooLarge", testPullSnapshot, "", 0, "", gitprovider.MaxDiffSize + 1, 0},
		{"FirstMetadataRateLimited", "", "", 0, "", 0, 1},
		{"DiffRateLimited", testPullSnapshot, "", 0, "", 0, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rawDiff := smallDiff
			if tt.size > 0 {
				rawDiff = strings.Repeat("x", tt.size)
			}
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/api/v3/repos/org/repo/pulls/1", r.URL.Path)
				assert.Equal(t, "no-cache", r.Header.Get("Cache-Control"))
				request := requests.Add(1)
				accept := "application/vnd.github+json"
				if request == 2 {
					accept = "application/vnd.github.diff"
				}
				assert.Equal(t, accept, r.Header.Get("Accept"))
				if request == tt.rateLimitAt {
					w.Header().Set("Retry-After", "60")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = w.Write([]byte(`{"message": "rate limit"}`))
					return
				}
				switch request {
				case 1:
					w.Header().Set("ETag", `"before"`)
					_, _ = w.Write([]byte(tt.before))
				case 2:
					_, _ = w.Write([]byte(rawDiff))
				case 3:
					assert.Equal(t, `"before"`, r.Header.Get("If-None-Match"))
					w.WriteHeader(tt.afterStatus)
					if tt.after != "" {
						_, _ = w.Write([]byte(tt.after))
					}
				default:
					assert.Fail(t, "unexpected request")
				}
			}))
			t.Cleanup(srv.Close)

			clock := quartz.NewMock(t)
			gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client(), gitprovider.WithClock(clock))
			require.NoError(t, err)
			diff, err := gp.FetchPullRequestDiff(t.Context(), "test-token", gitprovider.PRRef{Owner: "org", Repo: "repo", Number: 1})
			if tt.rateLimitAt != 0 {
				var rlErr *gitprovider.RateLimitError
				require.ErrorAs(t, err, &rlErr)
				assert.Equal(t, clock.Now().Add(time.Minute+gitprovider.RateLimitPadding), rlErr.RetryAfter)
				assert.Equal(t, tt.rateLimitAt, requests.Load())
				if tt.rateLimitAt == 1 {
					assert.ErrorContains(t, err, "read pull request metadata:")
				} else {
					assert.ErrorContains(t, err, "fetch pull request diff:")
				}
				return
			}
			if tt.size > gitprovider.MaxDiffSize {
				require.ErrorIs(t, err, gitprovider.ErrDiffTooLarge)
				assert.EqualValues(t, 2, requests.Load())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, rawDiff, diff.Contents)
			assert.Equal(t, tt.wantSHA, diff.HeadSHA)
			assert.EqualValues(t, 3, requests.Load())
		})
	}
}

const (
	testHeadSHA      = "0123456789abcdef0123456789abcdef01234567"
	testBaseSHA      = "123456789abcdef0123456789abcdef012345678"
	testPullSnapshot = `{"base":{"sha":"` + testBaseSHA + `"},"head":{"sha":"` + testHeadSHA + `"}}`
)

func TestFetchBranchDiff_Ratelimit(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, path, operation string
	}{
		{"Metadata", "", "read repository metadata:"},
		{"Compare", "/compare/main..." + testHeadSHA, "compare branch with default branch:"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v3/repos/org/repo" + tt.path:
					w.Header().Set("Retry-After", "60")
					w.WriteHeader(http.StatusTooManyRequests)
				case "/api/v3/repos/org/repo/commits/feat":
					_, _ = w.Write([]byte(testHeadSHA))
				default:
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"default_branch":"main"}`))
				}
			}))
			t.Cleanup(srv.Close)
			clock := quartz.NewMock(t)
			gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client(), gitprovider.WithClock(clock))
			require.NoError(t, err)

			_, err = gp.FetchBranchDiff(t.Context(), "test-token", gitprovider.BranchRef{Owner: "org", Repo: "repo", Branch: "feat"})
			var rlErr *gitprovider.RateLimitError
			require.ErrorAs(t, err, &rlErr)
			assert.ErrorContains(t, err, tt.operation)
			assert.Equal(t, clock.Now().Add(time.Minute+gitprovider.RateLimitPadding), rlErr.RetryAfter)
		})
	}
}

func TestFetchPullRequestStatus(t *testing.T) {
	t.Parallel()

	type review struct {
		ID    int64  `json:"id"`
		State string `json:"state"`
		User  struct {
			Login string `json:"login"`
		} `json:"user"`
	}

	makeReview := func(id int64, state, login string) review {
		r := review{ID: id, State: state}
		r.User.Login = login
		return r
	}

	tests := []struct {
		name             string
		pullJSON         string
		reviews          []review
		expectedState    gitprovider.PRState
		expectedDraft    bool
		changesRequested bool
	}{
		{
			name:             "OpenPR/NoReviews",
			pullJSON:         `{"state":"open","merged":false,"draft":false,"additions":10,"deletions":5,"changed_files":3,"head":{"sha":"abc123","ref":"feature-branch"}}`,
			reviews:          []review{},
			expectedState:    gitprovider.PRStateOpen,
			expectedDraft:    false,
			changesRequested: false,
		},
		{
			name:             "OpenPR/SingleChangesRequested",
			pullJSON:         `{"state":"open","merged":false,"draft":false,"additions":10,"deletions":5,"changed_files":3,"head":{"sha":"abc123","ref":"feature-branch"}}`,
			reviews:          []review{makeReview(1, "CHANGES_REQUESTED", "alice")},
			expectedState:    gitprovider.PRStateOpen,
			changesRequested: true,
		},
		{
			name:     "OpenPR/ChangesRequestedThenApproved",
			pullJSON: `{"state":"open","merged":false,"draft":false,"additions":10,"deletions":5,"changed_files":3,"head":{"sha":"abc123","ref":"feature-branch"}}`,
			reviews: []review{
				makeReview(1, "CHANGES_REQUESTED", "alice"),
				makeReview(2, "APPROVED", "alice"),
			},
			expectedState:    gitprovider.PRStateOpen,
			changesRequested: false,
		},
		{
			name:     "OpenPR/ChangesRequestedThenDismissed",
			pullJSON: `{"state":"open","merged":false,"draft":false,"additions":10,"deletions":5,"changed_files":3,"head":{"sha":"abc123","ref":"feature-branch"}}`,
			reviews: []review{
				makeReview(1, "CHANGES_REQUESTED", "alice"),
				makeReview(2, "DISMISSED", "alice"),
			},
			expectedState:    gitprovider.PRStateOpen,
			changesRequested: false,
		},
		{
			name:     "OpenPR/MultipleReviewersMixed",
			pullJSON: `{"state":"open","merged":false,"draft":false,"additions":10,"deletions":5,"changed_files":3,"head":{"sha":"abc123","ref":"feature-branch"}}`,
			reviews: []review{
				makeReview(1, "APPROVED", "alice"),
				makeReview(2, "CHANGES_REQUESTED", "bob"),
			},
			expectedState:    gitprovider.PRStateOpen,
			changesRequested: true,
		},
		{
			name:     "OpenPR/CommentedDoesNotAffect",
			pullJSON: `{"state":"open","merged":false,"draft":false,"additions":10,"deletions":5,"changed_files":3,"head":{"sha":"abc123","ref":"feature-branch"}}`,
			reviews: []review{
				makeReview(1, "COMMENTED", "alice"),
			},
			expectedState:    gitprovider.PRStateOpen,
			changesRequested: false,
		},
		{
			name:             "MergedPR",
			pullJSON:         `{"state":"closed","merged":true,"draft":false,"additions":10,"deletions":5,"changed_files":3,"head":{"sha":"abc123","ref":"feature-branch"}}`,
			reviews:          []review{},
			expectedState:    gitprovider.PRStateMerged,
			changesRequested: false,
		},
		{
			name:             "DraftPR",
			pullJSON:         `{"state":"open","merged":false,"draft":true,"additions":10,"deletions":5,"changed_files":3,"head":{"sha":"abc123","ref":"feature-branch"}}`,
			reviews:          []review{},
			expectedState:    gitprovider.PRStateOpen,
			expectedDraft:    true,
			changesRequested: false,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reviewsJSON, err := json.Marshal(tc.reviews)
			require.NoError(t, err)

			mux := http.NewServeMux()
			mux.HandleFunc("/api/v3/repos/owner/repo/pulls/1/reviews", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(reviewsJSON)
			})
			mux.HandleFunc("/api/v3/repos/owner/repo/pulls/1", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.pullJSON))
			})

			srv := httptest.NewServer(mux)
			defer srv.Close()

			gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
			require.NoError(t, err)

			require.NotNil(t, gp)

			before := time.Now().UTC()
			status, err := gp.FetchPullRequestStatus(
				context.Background(),
				"test-token",
				gitprovider.PRRef{Owner: "owner", Repo: "repo", Number: 1},
			)
			require.NoError(t, err)

			assert.Equal(t, tc.expectedState, status.State)
			assert.Equal(t, tc.expectedDraft, status.Draft)
			assert.Equal(t, tc.changesRequested, status.ChangesRequested)
			assert.Equal(t, "abc123", status.HeadSHA)
			assert.Equal(t, "feature-branch", status.HeadBranch)
			assert.Equal(t, int32(10), status.DiffStats.Additions)
			assert.Equal(t, int32(5), status.DiffStats.Deletions)
			assert.Equal(t, int32(3), status.DiffStats.ChangedFiles)
			assert.False(t, status.FetchedAt.IsZero())
			assert.True(t, !status.FetchedAt.Before(before), "FetchedAt should be >= test start time")
		})
	}
}

func TestResolveBranchPullRequest(t *testing.T) {
	t.Parallel()

	t.Run("Found", func(t *testing.T) {
		t.Parallel()

		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Verify query parameters.
			assert.Equal(t, "open", r.URL.Query().Get("state"))
			assert.Equal(t, "owner:feat", r.URL.Query().Get("head"))
			w.Header().Set("Content-Type", "application/json")
			// Use the test server's URL so ParsePullRequestURL
			// matches the provider's derived web host.
			htmlURL := fmt.Sprintf("https://%s/owner/repo/pull/42",
				strings.TrimPrefix(strings.TrimPrefix(srvURL, "http://"), "https://"))
			_, _ = fmt.Fprintf(w, `[{"html_url":%q,"number":42}]`, htmlURL)
		}))
		defer srv.Close()
		srvURL = srv.URL

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)

		require.NotNil(t, gp)

		prRef, err := gp.ResolveBranchPullRequest(
			context.Background(),
			"test-token",
			gitprovider.BranchRef{Owner: "owner", Repo: "repo", Branch: "feat"},
		)
		require.NoError(t, err)
		require.NotNil(t, prRef)
		assert.Equal(t, "owner", prRef.Owner)
		assert.Equal(t, "repo", prRef.Repo)
		assert.Equal(t, 42, prRef.Number)
	})

	t.Run("NoneOpen", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		}))
		defer srv.Close()

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)

		require.NotNil(t, gp)

		prRef, err := gp.ResolveBranchPullRequest(
			context.Background(),
			"test-token",
			gitprovider.BranchRef{Owner: "owner", Repo: "repo", Branch: "feat"},
		)
		require.NoError(t, err)
		assert.Nil(t, prRef)
	})

	t.Run("InvalidHTMLURL", func(t *testing.T) {
		t.Parallel()

		// If html_url can't be parsed as a PR URL, ResolveBranchPullRequest
		// returns nil, nil.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"html_url":"not-a-valid-url","number":42}]`))
		}))
		defer srv.Close()

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)

		require.NotNil(t, gp)

		prRef, err := gp.ResolveBranchPullRequest(
			context.Background(),
			"test-token",
			gitprovider.BranchRef{Owner: "owner", Repo: "repo", Branch: "feat"},
		)
		require.NoError(t, err)
		assert.Nil(t, prRef)
	})
}

func TestFetchBranchDiff(t *testing.T) {
	t.Parallel()

	const smallDiff = "diff --git a/file.go b/file.go\n--- a/file.go\n+++ b/file.go\n@@ -1 +1 @@\n-old\n+new\n"

	t.Run("OK", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/commits/") {
				assert.Equal(t, "application/vnd.github.sha", r.Header.Get("Accept"))
				assert.Equal(t, "/api/v3/repos/org/repo/commits/feat", r.URL.Path)
				_, _ = w.Write([]byte(testHeadSHA))
				return
			}
			if strings.Contains(r.URL.Path, "/compare/") {
				assert.Equal(t, "/api/v3/repos/org/repo/compare/main..."+testHeadSHA, r.URL.Path)
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte(smallDiff))
				return
			}
			// Repo metadata.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"default_branch":"main"}`))
		}))
		defer srv.Close()

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)

		require.NotNil(t, gp)

		diff, err := gp.FetchBranchDiff(
			context.Background(),
			"test-token",
			gitprovider.BranchRef{Owner: "org", Repo: "repo", Branch: "feat"},
		)
		require.NoError(t, err)
		assert.Equal(t, smallDiff, diff.Contents)
		assert.Equal(t, testHeadSHA, diff.HeadSHA)
	})

	t.Run("EmptyDefaultBranch", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"default_branch":""}`))
		}))
		defer srv.Close()

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)

		require.NotNil(t, gp)

		_, err = gp.FetchBranchDiff(
			context.Background(),
			"test-token",
			gitprovider.BranchRef{Owner: "org", Repo: "repo", Branch: "feat"},
		)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "default branch is empty")
	})

	t.Run("DiffTooLarge", func(t *testing.T) {
		t.Parallel()

		oversizeDiff := string(make([]byte, gitprovider.MaxDiffSize+1024))
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/commits/") {
				_, _ = w.Write([]byte(testHeadSHA))
				return
			}
			if strings.Contains(r.URL.Path, "/compare/") {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte(oversizeDiff))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"default_branch":"main"}`))
		}))
		defer srv.Close()

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)

		require.NotNil(t, gp)

		_, err = gp.FetchBranchDiff(
			context.Background(),
			"test-token",
			gitprovider.BranchRef{Owner: "org", Repo: "repo", Branch: "feat"},
		)
		assert.ErrorIs(t, err, gitprovider.ErrDiffTooLarge)
	})

	for _, tt := range []struct {
		name, body, wantErr string
		status              int
	}{
		{"BranchCommitNotFound", "", `resolve head commit of branch "feat": github request failed with status 404`, http.StatusNotFound},
		{"CommitResponseNotSHA", "not-a-sha", "not a SHA", http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mux := http.NewServeMux()
			mux.HandleFunc("/api/v3/repos/org/repo", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"default_branch":"main"}`))
			})
			mux.HandleFunc("/api/v3/repos/org/repo/commits/feat", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
			require.NoError(t, err)
			_, err = gp.FetchBranchDiff(t.Context(), "test-token", gitprovider.BranchRef{Owner: "org", Repo: "repo", Branch: "feat"})
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestGitHubFetchFileContents(t *testing.T) {
	t.Parallel()

	newProvider := func(t *testing.T, handler http.HandlerFunc) gitprovider.Provider {
		t.Helper()
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)
		return gp
	}
	ref := gitprovider.FileRef{Owner: "org", Repo: "repo", SHA: testHeadSHA, Path: "dir/my file#1.go"}

	for _, tt := range []struct {
		name, path, sha, wantErr string
	}{
		{"RepositoryRoot", ".", testHeadSHA, "invalid repository file path"},
		{"LeadingParentSegment", "../file.go", testHeadSHA, "invalid repository file path"},
		{"EmbeddedParentSegment", "dir/../file.go", testHeadSHA, "invalid repository file path"},
		{"EmbeddedCurrentSegment", "dir/./file.go", testHeadSHA, "invalid repository file path"},
		{"AbsolutePath", "/dir/file.go", testHeadSHA, "invalid repository file path"},
		{"EmptyPathSegment", "dir//file.go", testHeadSHA, "invalid repository file path"},
		{"MissingSHA", ref.Path, "", "invalid commit SHA"},
		{"BranchInsteadOfSHA", ref.Path, "main", "invalid commit SHA"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gp := newProvider(t, func(_ http.ResponseWriter, _ *http.Request) {
				assert.Fail(t, "invalid file ref must not make an HTTP request")
			})
			invalidRef := ref
			invalidRef.Path, invalidRef.SHA = tt.path, tt.sha
			_, err := gp.FetchFileContents(t.Context(), "test-token", invalidRef)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}

	for _, tt := range []struct{ name, owner, repo string }{
		{"DotOwner", ".", ref.Repo},
		{"DotDotOwner", "..", ref.Repo},
		{"DotRepo", ref.Owner, "."},
		{"DotDotRepo", ref.Owner, ".."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gp, err := gitprovider.New("github", "https://example.invalid/api/v3", &http.Client{
				Transport: testutil.RoundTripperFunc(func(*http.Request) (*http.Response, error) {
					t.Error("invalid repository ref must not reach the HTTP transport")
					return nil, xerrors.New("unexpected HTTP request")
				}),
			})
			require.NoError(t, err)
			invalidRef := ref
			invalidRef.Owner, invalidRef.Repo = tt.owner, tt.repo
			_, err = gp.FetchFileContents(t.Context(), "", invalidRef)
			require.ErrorContains(t, err, "invalid repository owner or name")
		})
	}

	t.Run("OK", func(t *testing.T) {
		t.Parallel()

		gp := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/v3/repos/org/repo/contents/dir/my%20file%231.go", r.URL.EscapedPath())
			assert.Equal(t, testHeadSHA, r.URL.Query().Get("ref"))
			assert.Equal(t, "application/vnd.github.raw", r.Header.Get("Accept"))
			assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
			// GitHub serves JSON files with the raw media type, unlike
			// submodule metadata.
			w.Header().Set("Content-Type", "application/vnd.github.raw; charset=utf-8")
			_, _ = w.Write([]byte(`{"name": "pkg"}`))
		})

		contents, err := gp.FetchFileContents(t.Context(), "test-token", ref)
		require.NoError(t, err)
		assert.Equal(t, `{"name": "pkg"}`, string(contents))
	})

	for _, tt := range []struct {
		name, contentType, body string
		status                  int
		wantErr                 error
	}{
		{"NotFound", "", "", http.StatusNotFound, gitprovider.ErrFileNotFound},
		{"Unauthorized", "", "", http.StatusUnauthorized, gitprovider.ErrUnauthorized},
		{"Forbidden", "", "", http.StatusForbidden, gitprovider.ErrUnauthorized},
		{"Submodule", "application/json; charset=utf-8", `{"type": "submodule", "submodule_git_url": "https://github.com/org/lib.git"}`, http.StatusOK, gitprovider.ErrNotRegularFile},
		{"TooLarge", "", strings.Repeat("x", int(gitprovider.MaxFileSize)+1), http.StatusOK, gitprovider.ErrFileTooLarge},
		{"LFSPointer", "", "version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 12\n", http.StatusOK, gitprovider.ErrFileStoredInLFS},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gp := newProvider(t, func(w http.ResponseWriter, _ *http.Request) {
				// GitHub sends rate limit headers on every response.
				w.Header().Set("X-Ratelimit-Remaining", "4999")
				w.Header().Set("X-Ratelimit-Reset", fmt.Sprintf("%d", time.Now().Add(time.Hour).Unix()))
				if tt.contentType != "" {
					w.Header().Set("Content-Type", tt.contentType)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := gp.FetchFileContents(t.Context(), "test-token", ref)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestEscapePathPreserveSlashes(t *testing.T) {
	t.Parallel()
	// The function is unexported, so test it indirectly via BuildBranchURL.
	// A branch with a space in a segment should be escaped, but slashes preserved.
	gp, err := gitprovider.New("github", "", nil)
	require.NoError(t, err)
	require.NotNil(t, gp)
	got := gp.BuildBranchURL("owner", "repo", "feat/my thing")
	assert.Equal(t, "https://github.com/owner/repo/tree/feat/my%20thing", got)
}

func TestConditionalRequestReuse(t *testing.T) {
	t.Parallel()

	t.Run("NotModifiedReusesCachedBody", func(t *testing.T) {
		t.Parallel()

		const etag = `"abc123etag"`
		var srvURL string
		var requests int

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
			// After the first response, the provider must revalidate
			// with the ETag we handed out.
			if inm := r.Header.Get("If-None-Match"); inm != "" {
				assert.Equal(t, etag, inm)
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			htmlURL := fmt.Sprintf("https://%s/owner/repo/pull/42",
				strings.TrimPrefix(strings.TrimPrefix(srvURL, "http://"), "https://"))
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("ETag", etag)
			_, _ = fmt.Fprintf(w, `[{"html_url":%q,"number":42}]`, htmlURL)
		}))
		defer srv.Close()
		srvURL = srv.URL

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)
		require.NotNil(t, gp)

		branch := gitprovider.BranchRef{Owner: "owner", Repo: "repo", Branch: "feat"}

		// Cold fetch: 200 + full body, populates the cache.
		first, err := gp.ResolveBranchPullRequest(context.Background(), "test-token", branch)
		require.NoError(t, err)
		require.NotNil(t, first)
		assert.Equal(t, 42, first.Number)

		// Warm fetch: server returns 304, provider reuses the cached
		// body and yields the same result.
		second, err := gp.ResolveBranchPullRequest(context.Background(), "test-token", branch)
		require.NoError(t, err)
		require.NotNil(t, second)
		assert.Equal(t, 42, second.Number)
		assert.Equal(t, first.Owner, second.Owner)
		assert.Equal(t, first.Repo, second.Repo)

		assert.Equal(t, 2, requests, "expected exactly two upstream requests")
	})

	t.Run("DifferentTokenDoesNotShareCache", func(t *testing.T) {
		t.Parallel()

		var srvURL string
		var conditionalRequests int

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("If-None-Match") != "" {
				conditionalRequests++
			}
			htmlURL := fmt.Sprintf("https://%s/owner/repo/pull/7",
				strings.TrimPrefix(strings.TrimPrefix(srvURL, "http://"), "https://"))
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("ETag", `"tok-etag"`)
			_, _ = fmt.Fprintf(w, `[{"html_url":%q,"number":7}]`, htmlURL)
		}))
		defer srv.Close()
		srvURL = srv.URL

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)
		require.NotNil(t, gp)

		branch := gitprovider.BranchRef{Owner: "owner", Repo: "repo", Branch: "feat"}

		_, err = gp.ResolveBranchPullRequest(context.Background(), "token-a", branch)
		require.NoError(t, err)
		// A different token must not reuse token-a's cached ETag.
		_, err = gp.ResolveBranchPullRequest(context.Background(), "token-b", branch)
		require.NoError(t, err)

		assert.Equal(t, 0, conditionalRequests,
			"a different token must not send If-None-Match from another token's cache")
	})

	t.Run("MalformedResponseNotCached", func(t *testing.T) {
		t.Parallel()

		const etag = `"poison-etag"`
		var conditionalRequests int

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("If-None-Match") != "" {
				conditionalRequests++
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("ETag", etag)
			// A body that cannot be decoded as a pull request list.
			_, _ = w.Write([]byte(`<html>proxy error</html>`))
		}))
		defer srv.Close()

		gp, err := gitprovider.New("github", srv.URL+"/api/v3", srv.Client())
		require.NoError(t, err)
		require.NotNil(t, gp)

		branch := gitprovider.BranchRef{Owner: "owner", Repo: "repo", Branch: "feat"}

		_, err = gp.ResolveBranchPullRequest(context.Background(), "test-token", branch)
		require.Error(t, err)

		_, err = gp.ResolveBranchPullRequest(context.Background(), "test-token", branch)
		require.Error(t, err)

		assert.Equal(t, 0, conditionalRequests,
			"a body that failed to decode must not be cached with its ETag")
	})
}
