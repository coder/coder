package externalauth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/coderd/externalauth/gitprovider"
	"github.com/coder/coder/v2/coderd/promoauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestConfigGitRequestMetrics(t *testing.T) {
	t.Parallel()

	const (
		token = "test-token"
		// Every response has this ETag, so a repeated JSON request is a
		// conditional request answered with 304. Diff requests are never
		// conditional.
		etag = `"unchanged"`
	)
	var failRequests atomic.Bool

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))

		var body string
		switch r.URL.Path {
		case "/api/v3/repos/owner/repo/issues/1":
			// Omit ETag so repeated calls return 200 instead of 304, keeping
			// issue request counts distinct from pull request counts.
			_, _ = w.Write([]byte(`{"title":"PR","state":"open"}`))
			return
		case "/api/v3/repos/owner/repo/pulls/1":
			isDiffRequest := r.Header.Get("Accept") == "application/vnd.github.diff"
			if isDiffRequest {
				if failRequests.Load() {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				body = "+added\n"
			} else {
				body = `{"title":"PR","state":"open","merged":false}`
			}
		case "/api/v3/repos/owner/repo/pulls/1/reviews":
			if failRequests.Load() {
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			body = `[]`
		case "/api/v3/repos/owner/repo/pulls":
			body = `[]`
		case "/api/v3/repos/owner/repo":
			body = `{"default_branch":"main"}`
		case "/api/v3/repos/owner/repo/compare/main...feature":
			body = "+added\n"
		default:
			t.Errorf("unexpected request: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}

		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	accessURL, err := url.Parse("https://coder.example.com")
	require.NoError(t, err)

	reg := prometheus.NewRegistry()
	factory := promoauth.NewFactory(reg)
	entries := []codersdk.ExternalAuthConfig{
		{
			ID:         "github-test",
			Type:       "github",
			ClientID:   "test-client",
			APIBaseURL: srv.URL + "/api/v3",
		},
	}
	configs, err := externalauth.ConvertConfig(t.Context(), testutil.Logger(t), factory, entries, accessURL, srv.Client())
	require.NoError(t, err)
	require.Len(t, configs, 1)

	provider, err := configs[0].Git()
	require.NoError(t, err)
	require.NotNil(t, provider)

	// A context client must not replace the external auth config's TLS client.
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, http.DefaultClient)
	ref := gitprovider.PRRef{Owner: "owner", Repo: "repo", Number: 1}
	branch := gitprovider.BranchRef{Owner: "owner", Repo: "repo", Branch: "feature"}

	// The first round gets full responses and the second round gets 304
	// responses for the JSON requests.
	for range 2 {
		_, err = provider.FetchPullRequestStatus(ctx, token, ref)
		require.NoError(t, err)

		_, err = provider.ResolveBranchPullRequest(ctx, token, branch)
		require.NoError(t, err)

		_, err = provider.FetchBranchDiff(ctx, token, branch)
		require.NoError(t, err)
	}

	// Extra list requests give every source a different set of counts, so
	// the comparison fails if two call sites swap their sources.
	for range 2 {
		_, err = provider.ResolveBranchPullRequest(ctx, token, branch)
		require.NoError(t, err)
	}

	_, err = provider.FetchPullRequestDiff(ctx, token, ref)
	require.NoError(t, err)

	// From here on, the reviews request returns 429 and the pull request
	// diff request returns 500.
	failRequests.Store(true)

	_, err = provider.FetchPullRequestStatus(ctx, token, ref)
	var rateLimitErr *gitprovider.RateLimitError
	require.ErrorAs(t, err, &rateLimitErr)

	_, err = provider.FetchPullRequestDiff(ctx, token, ref)
	require.ErrorContains(t, err, "500")

	require.NoError(t, promhelp.Compare(reg, `
# HELP coderd_oauth2_external_requests_total The total number of api calls made to external oauth2 providers. 'status_code' will be 0 if the request failed with no response.
# TYPE coderd_oauth2_external_requests_total counter
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderIssue",status_code="200"} 3
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderListPullRequests",status_code="200"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderListPullRequests",status_code="304"} 3
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderPullRequest",status_code="200"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderPullRequest",status_code="304"} 2
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderReviews",status_code="200"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderReviews",status_code="304"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderReviews",status_code="429"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderRepository",status_code="200"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderRepository",status_code="304"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderPullRequestDiff",status_code="200"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderPullRequestDiff",status_code="500"} 1
coderd_oauth2_external_requests_total{name="github-test",source="GitProviderBranchDiff",status_code="200"} 2
`, "coderd_oauth2_external_requests_total"))
}
