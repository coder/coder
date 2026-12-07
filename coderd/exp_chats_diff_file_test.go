package coderd_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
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
		diffContents      = "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n"
	)

	githubServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub sends rate limit headers on every response.
		w.Header().Set("X-Ratelimit-Remaining", "4999")
		w.Header().Set("X-Ratelimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		rateLimit := func() {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.Path, "/commits/"):
			if strings.HasSuffix(r.URL.EscapedPath(), url.PathEscape(rateLimitedBranch)) {
				rateLimit()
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
		DeploymentValues: coderdtest.DeploymentValues(t),
		ExternalAuthConfigs: []*externalauth.Config{
			{
				ID:           "github-test",
				Type:         "github",
				DisplayName:  "GitHub",
				Regex:        regexp.MustCompile(`^https?://` + regexp.QuoteMeta(host) + `(/.*)?$`),
				APIBaseURL:   githubServer.URL + "/api/v3",
				HTTPClient:   githubServer.Client(),
				RefreshGroup: new(singleflight.Group),
			},
		},
	})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	client := codersdk.NewExperimentalClient(rawClient)
	db := api.Database
	user := coderdtest.CreateFirstUser(t, client.Client)
	modelConfig := createChatModel(t, client)

	setupCtx := testutil.Context(t, testutil.WaitLong)
	linkExternalAuth := func(providerID string, userID uuid.UUID, token string) {
		_, err := db.InsertExternalAuthLink(dbauthz.AsSystemRestricted(setupCtx), database.InsertExternalAuthLinkParams{
			ProviderID:       providerID,
			UserID:           userID,
			OAuthAccessToken: token,
			OAuthExpiry:      dbtime.Now().Add(24 * time.Hour),
			CreatedAt:        dbtime.Now(),
			UpdatedAt:        dbtime.Now(),
		})
		require.NoError(t, err)
	}
	linkGitHub := func(userID uuid.UUID, token string) {
		linkExternalAuth("github-test", userID, token)
	}
	newChat := func(t *testing.T, ctx context.Context, ownerID uuid.UUID, refs ...codersdk.DiffStatusRef) database.Chat {
		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    user.OrganizationID,
			OwnerID:           ownerID,
			LastModelConfigID: modelConfig.ID,
			Title:             "remote diff",
		})
		for _, r := range refs {
			_, err := db.UpsertChatDiffStatusReference(
				dbauthz.AsSystemRestricted(ctx),
				database.UpsertChatDiffStatusReferenceParams{
					ChatID:          chat.ID,
					GitBranch:       r.GitBranch,
					GitRemoteOrigin: r.RemoteOrigin,
					StaleAt:         time.Now().UTC().Add(time.Hour),
				},
			)
			require.NoError(t, err)
		}
		return chat
	}

	ref := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: "feature/expand"}
	limitedRef := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: rateLimitedBranch}
	linkGitHub(user.UserID, ownerToken)
	chat := newChat(t, setupCtx, user.UserID, ref, limitedRef)

	t.Run("DiffReportsHeadSHA", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		diff, err := client.GetChatDiffContents(ctx, chat.ID, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		require.Equal(t, diffContents, diff.Diff)
		require.Equal(t, headSHA, diff.HeadSHA)
	})

	t.Run("DiffRateLimited", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		resp, err := client.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/chats/%s/diff", chat.ID), nil,
			codersdk.WithChatDiffStatusRef(limitedRef),
		)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
		retryAfter, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		require.NoError(t, err)
		require.InDelta(t, 60, retryAfter, 5)
	})
}
