package coderd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestGetChatDiffLocalFile(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	client, db := newChatClientWithDatabase(t)
	firstUser := coderdtest.CreateFirstUser(t, client.Client)
	_ = createChatModel(t, client)

	workspaceBuild := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OrganizationID: firstUser.OrganizationID,
		OwnerID:        firstUser.UserID,
	}).WithAgent().Do()
	repoRoot := startChatUploadAgent(t, client, workspaceBuild)
	chat := createBoundChat(ctx, t, client, firstUser.OrganizationID, workspaceBuild.Workspace.ID)

	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "max.txt"), bytes.Repeat([]byte("a"), int(codersdk.ChatDiffFileMaxSize)), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "large.txt"), bytes.Repeat([]byte("a"), int(codersdk.ChatDiffFileMaxSize)+1), 0o600))

	const crlf = "first\r\nsecond\r\n"
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "crlf.txt"), []byte(crlf), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "invalid.txt"), []byte{0xff}, 0o600))

	for _, tc := range []struct {
		name, path, want string
		status           int
	}{
		{"RawCRLF", "crlf.txt", crlf, http.StatusOK},
		{"InvalidUTF8", "invalid.txt", "", http.StatusUnprocessableEntity},
		{"NotFound", "missing.txt", "", http.StatusNotFound},
		{"MaxSize", "max.txt", strings.Repeat("a", int(codersdk.ChatDiffFileMaxSize)), http.StatusOK},
		{"TooLarge", "large.txt", "", http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			res, err := client.Request(ctx, http.MethodGet, "/api/v2/chats/"+chat.ID.String()+"/diff/local-file", nil,
				codersdk.WithQueryParam("repo_root", repoRoot), codersdk.WithQueryParam("path", tc.path),
			)
			require.NoError(t, err)
			defer res.Body.Close()

			require.Equal(t, tc.status, res.StatusCode)
			if tc.status == http.StatusOK {
				require.Equal(t, "no-store", res.Header.Get("Cache-Control"))

				var file codersdk.ChatDiffFileContents
				require.NoError(t, json.NewDecoder(res.Body).Decode(&file))
				require.Equal(t, tc.want, file.Contents)
			}
		})
	}

	t.Run("NoWorkspace", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		unboundChat, err := client.CreateChat(ctx, codersdk.CreateChatRequest{
			OrganizationID: firstUser.OrganizationID,
			Content: []codersdk.ChatInputPart{
				{Type: codersdk.ChatInputPartTypeText, Text: "no workspace"},
			},
		})
		require.NoError(t, err)

		_, err = client.GetChatDiffLocalFile(ctx, unboundChat.ID, repoRoot, "crlf.txt")
		sdkErr := requireSDKError(t, err, http.StatusBadRequest)
		require.Equal(t, "Chat has no workspace to read files from.", sdkErr.Message)
	})

	t.Run("OtherUser", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		otherClient, _ := coderdtest.CreateAnotherUser(t, client.Client, firstUser.OrganizationID)

		_, err := codersdk.NewExperimentalClient(otherClient).GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "crlf.txt")
		requireSDKError(t, err, http.StatusNotFound)
	})

	t.Run("AppConnectOnlyToken", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, token := dbgen.APIKey(t, db, database.APIKey{
			UserID: firstUser.UserID,
			Scopes: database.APIKeyScopes{
				database.ApiKeyScopeChat,
				database.ApiKeyScopeWorkspaceRead,
				database.ApiKeyScopeWorkspaceApplicationConnect,
			},
		})
		scopedClient := codersdk.NewExperimentalClient(codersdk.New(client.URL, codersdk.WithSessionToken(token)))

		_, err := scopedClient.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "crlf.txt")
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "requires SSH access")
	})
}
