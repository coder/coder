package coderd_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/coderd/promoauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// httpClientOAuth2Config sends provider requests through client.
type httpClientOAuth2Config struct {
	*testutil.OAuth2Config
	client *http.Client
}

func (c httpClientOAuth2Config) Do(_ context.Context, _ promoauth.Oauth2Source, req *http.Request) (*http.Response, error) {
	return c.client.Do(req)
}

func TestGetChatDiffFile(t *testing.T) {
	t.Parallel()

	const (
		ownerToken     = "owner-token"
		viewerToken    = "viewer-token"
		refreshedToken = "refreshed-token"
		unrelatedToken = "unrelated-token"

		pullRequestFile = "/api/v3/repos/upstream/project/contents/src/a%20%23.go?ref=refs%2Fpull%2F7%2Fhead"
		branchFile      = "/api/v3/repos/acme/fork/contents/main.go?ref=refs%2Fheads%2Ffeature%2Fbranch-only"
	)

	github := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == unrelatedToken {
			t.Error("sent a token for another provider")
		}

		switch requestURI := r.URL.RequestURI(); {
		case strings.Contains(requestURI, "/contents/denied.go"):
			w.WriteHeader(http.StatusForbidden)
		case strings.Contains(requestURI, "/contents/limited.go"):
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		case strings.Contains(requestURI, "/contents/broken.go"):
			w.WriteHeader(http.StatusInternalServerError)
		case requestURI == pullRequestFile, requestURI == branchFile:
			// Echo the token to show whose account read the file.
			_, _ = w.Write([]byte(token))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(github.Close)

	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		ExternalAuthConfigs: []*externalauth.Config{
			{
				ID:         "unrelated",
				Type:       "github",
				Regex:      regexp.MustCompile(`^https://other\.example/`),
				APIBaseURL: github.URL + "/api/v3",
				HTTPClient: github.Client(),
			},
			{
				ID:         "github",
				Type:       "github",
				Regex:      regexp.MustCompile(`^` + regexp.QuoteMeta(github.URL) + `/`),
				APIBaseURL: github.URL + "/api/v3",
				InstrumentedOAuth2Config: httpClientOAuth2Config{
					OAuth2Config: &testutil.OAuth2Config{Token: &oauth2.Token{
						AccessToken:  refreshedToken,
						RefreshToken: "refresh-token",
						Expiry:       time.Now().Add(time.Hour),
					}},
					client: github.Client(),
				},
				RefreshGroup: new(singleflight.Group),
			},
			{
				ID:         "gitlab",
				Type:       "gitlab",
				Regex:      regexp.MustCompile(`^https://gitlab\.example/`),
				APIBaseURL: "https://gitlab.example/api/v4",
			},
		},
	})
	owner := coderdtest.CreateFirstUser(t, client)
	ownerClient := codersdk.NewExperimentalClient(client)
	model := createChatModel(t, ownerClient)

	viewerRaw, viewer := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	viewerClient := codersdk.NewExperimentalClient(viewerRaw)
	expiredRaw, expired := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	expiredClient := codersdk.NewExperimentalClient(expiredRaw)
	unlinkedRaw, unlinked := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	unlinkedClient := codersdk.NewExperimentalClient(unlinkedRaw)

	for _, link := range []database.ExternalAuthLink{
		{ProviderID: "github", UserID: owner.UserID, OAuthAccessToken: ownerToken},
		{ProviderID: "github", UserID: viewer.ID, OAuthAccessToken: viewerToken},
		{ProviderID: "github", UserID: expired.ID, OAuthAccessToken: "expired-token", OAuthExpiry: time.Now().Add(-time.Hour)},
		{ProviderID: "unrelated", UserID: unlinked.ID, OAuthAccessToken: unrelatedToken},
	} {
		dbgen.ExternalAuthLink(t, api.Database, link)
	}

	chat := dbgen.Chat(t, api.Database, database.Chat{
		OrganizationID:    owner.OrganizationID,
		OwnerID:           owner.UserID,
		LastModelConfigID: model.ID,
	})
	pullRequestRef := codersdk.DiffStatusRef{RemoteOrigin: github.URL + "/acme/fork.git", GitBranch: "feature/pull-request"}
	branchRef := codersdk.DiffStatusRef{RemoteOrigin: github.URL + "/acme/fork.git", GitBranch: "feature/branch-only"}
	gitlabRef := codersdk.DiffStatusRef{RemoteOrigin: "https://gitlab.example/acme/project.git", GitBranch: "main"}
	setupCtx := testutil.Context(t, testutil.WaitLong)
	for ref, pullRequestURL := range map[codersdk.DiffStatusRef]string{
		pullRequestRef: github.URL + "/upstream/project/pull/7",
		branchRef:      "",
		gitlabRef:      "",
	} {
		_, err := api.Database.UpsertChatDiffStatusReference(dbauthz.AsSystemRestricted(setupCtx), database.UpsertChatDiffStatusReferenceParams{
			ChatID:          chat.ID,
			GitBranch:       ref.GitBranch,
			GitRemoteOrigin: ref.RemoteOrigin,
			Url:             sql.NullString{String: pullRequestURL, Valid: pullRequestURL != ""},
			StaleAt:         time.Now().Add(time.Hour),
		})
		require.NoError(t, err)
	}
	require.NoError(t, ownerClient.UpdateChatACL(setupCtx, chat.ID, codersdk.UpdateChatACL{
		UserRoles: map[string]codersdk.ChatRole{
			viewer.ID.String():   codersdk.ChatRoleRead,
			expired.ID.String():  codersdk.ChatRoleRead,
			unlinked.ID.String(): codersdk.ChatRoleRead,
		},
	}))

	for _, tc := range []struct {
		name   string
		client *codersdk.ExperimentalClient
		ref    codersdk.DiffStatusRef
		path   string
		want   string
		status int
	}{
		{name: "PullRequestAsViewer", client: viewerClient, ref: pullRequestRef, path: "src/a #.go", want: viewerToken},
		{name: "BranchAsViewer", client: viewerClient, ref: branchRef, path: "main.go", want: viewerToken},
		{name: "ExpiredToken", client: expiredClient, ref: branchRef, path: "main.go", want: refreshedToken},
		{name: "UnlinkedViewer", client: unlinkedClient, ref: pullRequestRef, path: "src/a #.go", status: http.StatusForbidden},
		{name: "PathLeavesRepository", client: viewerClient, ref: pullRequestRef, path: "../../other/contents/main.go", status: http.StatusBadRequest},
		{name: "UntrackedRef", client: viewerClient, ref: codersdk.DiffStatusRef{RemoteOrigin: github.URL + "/acme/other.git", GitBranch: "main"}, path: "main.go", status: http.StatusNotFound},
		{name: "UnsupportedProvider", client: viewerClient, ref: gitlabRef, path: "main.go", status: http.StatusUnprocessableEntity},
		{name: "MissingFile", client: viewerClient, ref: pullRequestRef, path: "missing.go", status: http.StatusNotFound},
		{name: "AccessDenied", client: viewerClient, ref: pullRequestRef, path: "denied.go", status: http.StatusForbidden},
		{name: "RateLimited", client: viewerClient, ref: pullRequestRef, path: "limited.go", status: http.StatusTooManyRequests},
		{name: "ProviderError", client: viewerClient, ref: pullRequestRef, path: "broken.go", status: http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			file, err := tc.client.GetChatDiffFile(ctx, chat.ID, tc.path, codersdk.WithChatDiffStatusRef(tc.ref))
			if tc.status != 0 {
				requireSDKError(t, err, tc.status)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.want, file.Contents)
		})
	}

	t.Run("ChatNotShared", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		otherRaw, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
		_, err := codersdk.NewExperimentalClient(otherRaw).GetChatDiffFile(ctx, chat.ID, "main.go")
		requireSDKError(t, err, http.StatusNotFound)
	})

	t.Run("PrimaryRef", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		singleRef := dbgen.Chat(t, api.Database, database.Chat{
			OrganizationID:    owner.OrganizationID,
			OwnerID:           owner.UserID,
			LastModelConfigID: model.ID,
		})
		_, err := api.Database.UpsertChatDiffStatusReference(dbauthz.AsSystemRestricted(ctx), database.UpsertChatDiffStatusReferenceParams{
			ChatID:          singleRef.ID,
			GitBranch:       branchRef.GitBranch,
			GitRemoteOrigin: branchRef.RemoteOrigin,
			StaleAt:         time.Now().Add(time.Hour),
		})
		require.NoError(t, err)

		file, err := ownerClient.GetChatDiffFile(ctx, singleRef.ID, "main.go")
		require.NoError(t, err)
		require.Equal(t, ownerToken, file.Contents)
	})
}
