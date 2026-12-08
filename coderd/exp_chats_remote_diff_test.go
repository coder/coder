package coderd_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/singleflight"

	"github.com/coder/coder/v2/coderd/aibridgedtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestGetChatRemoteDiff(t *testing.T) {
	t.Parallel()

	const (
		ownerToken        = "owner-git-token"
		headSHA           = "0123456789abcdef0123456789abcdef01234567"
		rateLimitedBranch = "feature/limited"
		estimatedBranch   = "feature/estimated"
		pullRequestBranch = "feature/pr"
		diffContents      = "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n"
	)

	githubServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub sends rate limit headers on every response.
		w.Header().Set("X-Ratelimit-Remaining", "4999")
		w.Header().Set("X-Ratelimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			if r.URL.Query().Get("head") == "acme:"+pullRequestBranch {
				_, _ = fmt.Fprintf(w, `[{"html_url":"https://%s/acme/project/pull/1"}]`, r.Host)
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case strings.HasSuffix(r.URL.Path, "/pulls/1"):
			if r.Header.Get("Accept") == "application/vnd.github.diff" {
				_, _ = w.Write([]byte(diffContents))
				return
			}
			_, _ = fmt.Fprintf(w, `{"base":{"sha":"%s"},"head":{"sha":"%s"}}`, strings.Repeat("a", 40), headSHA)
		case strings.Contains(r.URL.Path, "/commits/"):
			switch r.URL.EscapedPath() {
			case "/api/v3/repos/acme/project/commits/" + url.PathEscape(rateLimitedBranch):
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			case "/api/v3/repos/acme/project/commits/" + url.PathEscape(estimatedBranch):
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(headSHA))
		case strings.Contains(r.URL.Path, "/compare/"):
			_, _ = w.Write([]byte(diffContents))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"default_branch": "main"}`))
		}
	}))
	t.Cleanup(githubServer.Close)
	host := strings.TrimPrefix(githubServer.URL, "https://")
	origin := "https://" + host + "/acme/project.git"

	rawClient, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		ExternalAuthConfigs: []*externalauth.Config{{
			ID:           "github-test",
			Type:         "github",
			DisplayName:  "GitHub",
			Regex:        regexp.MustCompile(`^https?://` + regexp.QuoteMeta(host) + `(/.*)?$`),
			APIBaseURL:   githubServer.URL + "/api/v3",
			HTTPClient:   githubServer.Client(),
			RefreshGroup: new(singleflight.Group),
		}},
	})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	client := codersdk.NewExperimentalClient(rawClient)
	db := api.Database
	user := coderdtest.CreateFirstUser(t, client.Client)
	modelConfig := createChatModel(t, client)

	setupCtx := dbauthz.AsSystemRestricted(testutil.Context(t, testutil.WaitLong))
	_, err := db.InsertExternalAuthLink(setupCtx, database.InsertExternalAuthLinkParams{
		ProviderID:       "github-test",
		UserID:           user.UserID,
		OAuthAccessToken: ownerToken,
		OAuthExpiry:      dbtime.Now().Add(24 * time.Hour),
		CreatedAt:        dbtime.Now(),
		UpdatedAt:        dbtime.Now(),
	})
	require.NoError(t, err)
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    user.OrganizationID,
		OwnerID:           user.UserID,
		LastModelConfigID: modelConfig.ID,
		Title:             "remote diff",
	})
	refFor := func(branch string) codersdk.DiffStatusRef {
		return codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: branch}
	}
	const branchDiff = "feature/expand"
	for _, branch := range []string{branchDiff, pullRequestBranch, rateLimitedBranch, estimatedBranch} {
		_, err := db.UpsertChatDiffStatusReference(setupCtx, database.UpsertChatDiffStatusReferenceParams{
			ChatID:          chat.ID,
			GitBranch:       branch,
			GitRemoteOrigin: origin,
			StaleAt:         time.Now().UTC().Add(time.Hour),
		})
		require.NoError(t, err)
	}

	for _, branch := range []string{branchDiff, pullRequestBranch} {
		t.Run(branch, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			diff, err := client.GetChatDiffContents(ctx, chat.ID, codersdk.WithChatDiffStatusRef(refFor(branch)))
			require.NoError(t, err)
			require.Equal(t, diffContents, diff.Diff)
			require.Equal(t, headSHA, diff.HeadSHA)
			if branch == pullRequestBranch {
				require.NotNil(t, diff.PullRequestURL)
				require.Equal(t, githubServer.URL+"/acme/project/pull/1", *diff.PullRequestURL)
			}
		})
	}

	for _, tt := range []struct{ branch, detail string }{
		{rateLimitedBranch, "The git provider rate limits requests until"},
		{estimatedBranch, "The git provider sent no usable retry time. Try again in at least a minute."},
	} {
		t.Run(tt.branch, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			resp, err := client.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/chats/%s/diff", chat.ID), nil,
				codersdk.WithChatDiffStatusRef(refFor(tt.branch)),
			)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
			retryAfter, err := strconv.Atoi(resp.Header.Get("Retry-After"))
			require.NoError(t, err)
			require.InDelta(t, 60, retryAfter, 5)
			var body codersdk.Response
			require.NoError(t, codersdk.ReadBodyAsJSON(resp, &body))
			require.Contains(t, body.Detail, tt.detail)
		})
	}
}
