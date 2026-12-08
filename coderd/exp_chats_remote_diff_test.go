package coderd_test

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestGetChatRemoteDiff(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	const (
		sha         = "0123456789abcdef0123456789abcdef01234567"
		patch       = "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n"
		ownerToken  = "owner-token"
		viewerToken = "viewer-token"
	)
	var reads atomic.Int32
	var revoked atomic.Bool
	github := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/acme/fork/pulls":
			_, _ = io.WriteString(w, `[]`)
		case "/api/v3/repos/upstream/project/pulls/7":
			if r.Header.Get("Authorization") != "Bearer "+ownerToken {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.Header.Get("Accept") == "application/vnd.github.diff" {
				_, _ = io.WriteString(w, patch)
				return
			}
			_, _ = io.WriteString(w, `{"base":{"sha":"`+strings.Repeat("b", 40)+`"},"head":{"sha":"`+sha+`"}}`)
		case "/viewer/api/v3/repos/upstream/project/contents/main.go":
			reads.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+viewerToken || r.URL.Query().Get("ref") != sha || revoked.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, "new\n")
		case "/viewer/api/v3/repos/upstream/project/contents/non-utf8":
			_, _ = w.Write([]byte{0xff})
		case "/viewer/api/v3/repos/upstream/project/contents/unlinked", "/viewer/api/v3/repos/upstream/project/contents/untracked":
			t.Error("denied file read reached GitHub")
			w.WriteHeader(http.StatusTeapot)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(github.Close)
	originPattern := regexp.MustCompile(`^` + regexp.QuoteMeta(github.URL) + `/`)
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		ExternalAuthConfigs: []*externalauth.Config{
			{ID: "github", Type: "github", Regex: originPattern, APIBaseURL: github.URL + "/api/v3", HTTPClient: github.Client()},
			{ID: "github-viewer", Type: "github", Regex: originPattern, APIBaseURL: github.URL + "/viewer/api/v3", HTTPClient: github.Client()},
			{ID: "github-unrelated", Type: "github", Regex: regexp.MustCompile(`^https://other\.example/`), APIBaseURL: github.URL + "/viewer/api/v3", HTTPClient: github.Client()},
		},
	})
	owner := coderdtest.CreateFirstUser(t, client)
	ownerClient := codersdk.NewExperimentalClient(client)
	model := createChatModel(t, ownerClient)
	viewerClient, viewer := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	unlinkedClient, unlinked := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	for _, link := range []database.ExternalAuthLink{
		{ProviderID: "github", UserID: owner.UserID, OAuthAccessToken: ownerToken},
		{ProviderID: "github-viewer", UserID: viewer.ID, OAuthAccessToken: viewerToken},
		{ProviderID: "github-unrelated", UserID: unlinked.ID, OAuthAccessToken: "unrelated-token"},
	} {
		dbgen.ExternalAuthLink(t, api.Database, link)
	}
	chat := dbgen.Chat(t, api.Database, database.Chat{
		OrganizationID: owner.OrganizationID, OwnerID: owner.UserID, LastModelConfigID: model.ID, Title: "remote diff file",
	})
	ref := codersdk.DiffStatusRef{RemoteOrigin: github.URL + "/acme/fork.git", GitBranch: "feature/expand"}
	_, err := api.Database.UpsertChatDiffStatusReference(dbauthz.AsSystemRestricted(ctx), database.UpsertChatDiffStatusReferenceParams{
		ChatID: chat.ID, GitBranch: ref.GitBranch, GitRemoteOrigin: ref.RemoteOrigin, StaleAt: time.Now().Add(time.Hour),
		Url: sql.NullString{Valid: true, String: github.URL + "/upstream/project/pull/7"},
	})
	require.NoError(t, err)
	require.NoError(t, ownerClient.UpdateChatACL(ctx, chat.ID, codersdk.UpdateChatACL{
		UserRoles: map[string]codersdk.ChatRole{viewer.ID.String(): codersdk.ChatRoleRead, unlinked.ID.String(): codersdk.ChatRoleRead},
	}))

	viewerSDK := codersdk.NewExperimentalClient(viewerClient)
	unlinkedSDK := codersdk.NewExperimentalClient(unlinkedClient)
	selector := codersdk.WithChatDiffStatusRef(ref)
	t.Run("RevokedProviderAccessIsNotCached", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		diff, err := ownerClient.GetChatDiffContents(ctx, chat.ID, selector)
		require.NoError(t, err)
		require.Equal(t, patch, diff.Diff)
		require.Equal(t, sha, diff.HeadSHA)

		res, err := viewerSDK.Request(ctx, http.MethodGet, "/api/v2/chats/"+chat.ID.String()+"/diff/file", nil,
			selector, codersdk.WithQueryParam("sha", diff.HeadSHA), codersdk.WithQueryParam("path", "main.go"))
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
		var file codersdk.ChatDiffFileContents
		require.NoError(t, json.NewDecoder(res.Body).Decode(&file))
		require.Equal(t, "new\n", file.Contents)

		revoked.Store(true)
		_, err = viewerSDK.GetChatDiffFile(ctx, chat.ID, sha, "main.go", selector)
		requireSDKError(t, err, http.StatusNotFound)
		require.EqualValues(t, 2, reads.Load())
	})

	t.Run("UnrelatedCredential", func(t *testing.T) {
		t.Parallel()
		_, err := unlinkedSDK.GetChatDiffFile(t.Context(), chat.ID, sha, "unlinked", selector)
		requireSDKError(t, err, http.StatusForbidden)
	})
	t.Run("UntrackedRepository", func(t *testing.T) {
		t.Parallel()
		unknown := codersdk.WithChatDiffStatusRef(codersdk.DiffStatusRef{RemoteOrigin: github.URL + "/upstream/project", GitBranch: ref.GitBranch})
		_, err := viewerSDK.GetChatDiffFile(t.Context(), chat.ID, sha, "untracked", unknown)
		requireSDKError(t, err, http.StatusNotFound)
	})
	t.Run("NonUTF8", func(t *testing.T) {
		t.Parallel()
		_, err := viewerSDK.GetChatDiffFile(t.Context(), chat.ID, sha, "non-utf8", selector)
		requireSDKError(t, err, http.StatusUnprocessableEntity)
	})
}
