package coderd_test

import (
	"bytes"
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
	"github.com/coder/websocket"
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

	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "src", "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "max.txt"), bytes.Repeat([]byte("a"), int(codersdk.ChatDiffFileMaxSize)), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "large.txt"), bytes.Repeat([]byte("a"), int(codersdk.ChatDiffFileMaxSize)+1), 0o600))

	t.Run("Success", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		file, err := client.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "src/main.go")
		require.NoError(t, err)
		require.Equal(t, "package main\n\nfunc main() {}\n", file.Contents)
	})

	t.Run("NotFound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "missing.txt")
		sdkErr := requireSDKError(t, err, http.StatusNotFound)
		require.Equal(t, "File no longer exists in the workspace.", sdkErr.Message)
	})

	t.Run("PathEscapesRoot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		for name, path := range map[string]string{
			"ParentDir": "../large.txt",
			"Absolute":  repoRoot + "/large.txt",
		} {
			t.Run(name, func(t *testing.T) {
				_, err := client.GetChatDiffLocalFile(ctx, chat.ID, filepath.Join(repoRoot, "src"), path)
				requireSDKError(t, err, http.StatusBadRequest)
			})
		}
	})

	t.Run("MissingPath", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "")
		requireSDKError(t, err, http.StatusBadRequest)
	})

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

		_, err = client.GetChatDiffLocalFile(ctx, unboundChat.ID, repoRoot, "src/main.go")
		sdkErr := requireSDKError(t, err, http.StatusBadRequest)
		require.Equal(t, "Chat has no workspace to read files from.", sdkErr.Message)
	})

	t.Run("MaxSize", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		file, err := client.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "max.txt")
		require.NoError(t, err)
		require.Len(t, file.Contents, int(codersdk.ChatDiffFileMaxSize))
	})

	t.Run("TooLarge", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "large.txt")
		requireSDKError(t, err, http.StatusRequestEntityTooLarge)
	})

	t.Run("OtherUser", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		otherClient, _ := coderdtest.CreateAnotherUser(t, client.Client, firstUser.OrganizationID)
		_, err := codersdk.NewExperimentalClient(otherClient).GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "src/main.go")
		requireSDKError(t, err, http.StatusNotFound)
	})

	t.Run("AppConnectOnlyToken", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// chat:* cannot be requested through the token API, so insert
		// the scoped key directly.
		_, token := dbgen.APIKey(t, db, database.APIKey{
			UserID: firstUser.UserID,
			Scopes: database.APIKeyScopes{
				database.ApiKeyScopeChat,
				database.ApiKeyScopeWorkspaceRead,
				database.ApiKeyScopeWorkspaceApplicationConnect,
			},
		})
		scopedClient := codersdk.NewExperimentalClient(codersdk.New(client.URL, codersdk.WithSessionToken(token)))

		_, err := scopedClient.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "src/main.go")
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "requires SSH access")

		// /stream/git sends diffs, not whole files, so it does not need SSH.
		wsURL := strings.Replace(client.URL.String(), "http", "ws", 1) + "/api/v2/chats/" + chat.ID.String() + "/stream/git"
		conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader: http.Header{codersdk.SessionTokenHeader: {token}},
		})
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		require.NoError(t, err)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	})
}
