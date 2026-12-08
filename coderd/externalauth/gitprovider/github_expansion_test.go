package gitprovider_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/externalauth/gitprovider"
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
