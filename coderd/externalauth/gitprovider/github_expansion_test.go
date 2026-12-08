package gitprovider_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/externalauth/gitprovider"
	"github.com/coder/coder/v2/codersdk"
)

func TestGitHubPullRequestDiffWithHead(t *testing.T) {
	t.Parallel()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name                    string
		before, after, wantHead string
	}{
		{name: "Stable", before: sha, after: sha, wantHead: sha},
		{name: "Moved", before: sha, after: strings.Repeat("a", 40)},
		{name: "HeadUnavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var patchRead atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Accept") == "application/vnd.github.diff" {
					patchRead.Store(true)
					_, _ = io.WriteString(w, "patch")
					return
				}
				// Snapshot reads are separated by the patch request.
				head := tc.before
				if patchRead.Load() {
					head = tc.after
				}
				if r.Header.Get("If-None-Match") != "" {
					t.Error("revision lookup must not use a cached snapshot")
				}
				if head == "" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = fmt.Fprintf(w, `{"base":{"sha":%q},"head":{"sha":%q}}`, strings.Repeat("b", 40), head)
			}))
			t.Cleanup(srv.Close)
			gp, err := gitprovider.New("github", srv.URL, srv.Client())
			require.NoError(t, err)
			expandable, ok := gp.(gitprovider.DiffWithHead)
			require.True(t, ok)
			diff, head, err := expandable.FetchPullRequestDiffWithHead(t.Context(), "token", gitprovider.PRRef{Owner: "acme", Repo: "project", Number: 1})
			require.NoError(t, err)
			require.Equal(t, "patch", diff)
			require.Equal(t, tc.wantHead, head)
		})
	}
}

func TestGitHubBranchDiffWithHead(t *testing.T) {
	t.Parallel()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name, headResponse, compareRevision, wantHead string
	}{
		{name: "Pinned", headResponse: sha, compareRevision: sha, wantHead: sha},
		{name: "HeadUnavailable", headResponse: "invalid", compareRevision: "feature%2Fexample"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.EscapedPath() {
				case "/repos/acme/project":
					_, _ = io.WriteString(w, `{"default_branch":"main"}`)
				case "/repos/acme/project/commits/feature%2Fexample":
					_, _ = io.WriteString(w, tc.headResponse)
				case "/repos/acme/project/compare/main..." + tc.compareRevision:
					_, _ = io.WriteString(w, "patch")
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			gp, err := gitprovider.New("github", srv.URL, srv.Client())
			require.NoError(t, err)
			expandable, ok := gp.(gitprovider.DiffWithHead)
			require.True(t, ok)
			diff, head, err := expandable.FetchBranchDiffWithHead(t.Context(), "token", gitprovider.BranchRef{Owner: "acme", Repo: "project", Branch: "feature/example"})
			require.NoError(t, err)
			require.Equal(t, "patch", diff)
			require.Equal(t, tc.wantHead, head)
		})
	}
}

func TestGitHubFileReader(t *testing.T) {
	t.Parallel()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name, mediaType, body string
		status                int
		wantErr               error
	}{
		{name: "AtLimit", body: strings.Repeat("x", int(codersdk.ChatDiffFileMaxSize))},
		{name: "TooLarge", body: strings.Repeat("x", int(codersdk.ChatDiffFileMaxSize)+1), wantErr: gitprovider.ErrFileTooLarge},
		{name: "DirectoryOrSubmodule", mediaType: "application/json; charset=utf-8", body: `{"type":"dir"}`, wantErr: gitprovider.ErrNotRegularFile},
		{name: "LFSPointer", body: "version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 1000\n", wantErr: gitprovider.ErrFileStoredInLFS},
		{name: "ForbiddenWithNormalQuotaHeaders", status: http.StatusForbidden, wantErr: gitprovider.ErrUnauthorized},
		{name: "RateLimitedWithoutRetryHint", status: http.StatusTooManyRequests},
		{name: "NoRedirect", status: http.StatusFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !assert.Equal(t, "/repos/acme/project/contents/src/a%20%23.go", r.URL.EscapedPath()) {
					http.NotFound(w, r)
					return
				}
				assert.Equal(t, sha, r.URL.Query().Get("ref"))
				assert.Equal(t, "Bearer token", r.Header.Get("Authorization"))
				assert.Equal(t, "application/vnd.github.raw", r.Header.Get("Accept"))
				assert.Contains(t, r.Header.Get("Cache-Control"), "no-store")
				if tc.status == http.StatusForbidden {
					w.Header().Set("X-Ratelimit-Reset", "4102444800")
				}
				if tc.status == http.StatusFound {
					w.Header().Set("Location", "/unexpected")
				}
				if tc.mediaType != "" {
					w.Header().Set("Content-Type", tc.mediaType)
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			gp, err := gitprovider.New("github", srv.URL, srv.Client())
			require.NoError(t, err)
			reader, ok := gp.(gitprovider.FileReader)
			require.True(t, ok)
			contents, err := reader.FetchFileContents(t.Context(), "token", gitprovider.FileRef{Owner: "acme", Repo: "project", SHA: sha, Path: "src/a #.go"})
			switch {
			case tc.wantErr != nil:
				require.ErrorIs(t, err, tc.wantErr)
			case tc.status == http.StatusTooManyRequests:
				var limitErr *gitprovider.RateLimitError
				require.ErrorAs(t, err, &limitErr)
			case tc.status == http.StatusFound:
				require.ErrorContains(t, err, "status 302")
			default:
				require.NoError(t, err)
				require.Equal(t, tc.body, string(contents))
			}
		})
	}
}
