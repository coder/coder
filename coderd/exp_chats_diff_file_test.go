package coderd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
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

		pullRequestBlob = "abc0001"
		branchBlob      = "abc0002"
		tooLargeBlob    = "abc0003"
		deniedBlob      = "abc0004"
		limitedBlob     = "abc0005"
		brokenBlob      = "abc0006"
		missingBlob     = "abc0007"
	)

	github := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == unrelatedToken {
			t.Error("sent a token for another provider")
		}

		var query struct {
			Variables struct{ Owner, Repo, BlobID string }
		}
		if err := json.NewDecoder(r.Body).Decode(&query); err != nil || r.URL.Path != "/api/graphql" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		repository := query.Variables.Owner + "/" + query.Variables.Repo
		switch blobID := query.Variables.BlobID; {
		case blobID == limitedBlob:
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		case blobID == brokenBlob:
			w.WriteHeader(http.StatusInternalServerError)
		case blobID == deniedBlob:
			_, _ = w.Write([]byte(`{"data":{"repository":null},"errors":[{"type":"FORBIDDEN","message":"SAML enforcement"}]}`))
		case blobID == tooLargeBlob:
			_, _ = w.Write([]byte(`{"data":{"repository":{"object":{"text":"partial","isTruncated":true}}}}`))
		case blobID == pullRequestBlob && repository == "upstream/project",
			blobID == branchBlob && repository == "acme/fork":
			// Echo the token to show whose account read the file.
			_, _ = fmt.Fprintf(w, `{"data":{"repository":{"object":{"text":%q,"isTruncated":false}}}}`, token)
		default:
			_, _ = w.Write([]byte(`{"data":{"repository":{"object":null}}}`))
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
		blobID string
		want   string
		status int
	}{
		{name: "PullRequestAsViewer", client: viewerClient, ref: pullRequestRef, blobID: pullRequestBlob, want: viewerToken},
		{name: "BranchAsViewer", client: viewerClient, ref: branchRef, blobID: branchBlob, want: viewerToken},
		{name: "ExpiredToken", client: expiredClient, ref: branchRef, blobID: branchBlob, want: refreshedToken},
		{name: "UnlinkedViewer", client: unlinkedClient, ref: pullRequestRef, blobID: pullRequestBlob, status: http.StatusForbidden},
		{name: "NotABlobID", client: viewerClient, ref: pullRequestRef, blobID: "main:secret.go", status: http.StatusBadRequest},
		{name: "UntrackedRef", client: viewerClient, ref: codersdk.DiffStatusRef{RemoteOrigin: github.URL + "/acme/other.git", GitBranch: "main"}, blobID: branchBlob, status: http.StatusNotFound},
		{name: "UnsupportedProvider", client: viewerClient, ref: gitlabRef, blobID: branchBlob, status: http.StatusUnprocessableEntity},
		{name: "TooLarge", client: viewerClient, ref: pullRequestRef, blobID: tooLargeBlob, status: http.StatusRequestEntityTooLarge},
		{name: "MissingFile", client: viewerClient, ref: pullRequestRef, blobID: missingBlob, status: http.StatusNotFound},
		{name: "AccessDenied", client: viewerClient, ref: pullRequestRef, blobID: deniedBlob, status: http.StatusForbidden},
		{name: "RateLimited", client: viewerClient, ref: pullRequestRef, blobID: limitedBlob, status: http.StatusTooManyRequests},
		{name: "ProviderError", client: viewerClient, ref: pullRequestRef, blobID: brokenBlob, status: http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			file, err := tc.client.GetChatDiffFile(ctx, chat.ID, tc.blobID, codersdk.WithChatDiffStatusRef(tc.ref))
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
		_, err := codersdk.NewExperimentalClient(otherRaw).GetChatDiffFile(ctx, chat.ID, branchBlob)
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

		file, err := ownerClient.GetChatDiffFile(ctx, singleRef.ID, branchBlob)
		require.NoError(t, err)
		require.Equal(t, ownerToken, file.Contents)
	})
}
