package coderd_test

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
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

	// The agent serves files that are in the chat's diff: changed files
	// in a repository holding a path the chat wrote.
	git := func(args ...string) {
		t.Helper()
		//nolint:gosec // The test passes fixed git arguments.
		cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@test.com"}, args...)...)
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
	git("init")
	require.NoError(t, os.MkdirAll(filepath.Join(repoRoot, "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "src", "main.go"), []byte("package main\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "unchanged.txt"), []byte("same\n"), 0o600))
	git("add", ".")
	git("commit", "-m", "initial")
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "src", "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600))
	require.NoError(t, os.WriteFile(
		filepath.Join(repoRoot, "large.txt"),
		bytes.Repeat([]byte("a"), int(codersdk.ChatDiffFileMaxSize)+1),
		0o600,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(repoRoot, "max.txt"),
		bytes.Repeat([]byte("a"), int(codersdk.ChatDiffFileMaxSize)),
		0o600,
	))
	git("add", "large.txt", "max.txt")
	// A write through the agent's file API with the chat header records
	// the path for the chat, as the chat's file tools do.
	conn, err := workspacesdk.New(client.Client).DialAgent(ctx, workspaceBuild.Agents[0].ID, &workspacesdk.DialAgentOptions{
		Logger: testutil.Logger(t),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetExtraHeaders(http.Header{workspacesdk.CoderChatIDHeader: {chat.ID.String()}})
	require.NoError(t, conn.WriteFile(ctx, filepath.Join(repoRoot, "notes.txt"), strings.NewReader("notes\n")))

	t.Run("Success", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		file, err := client.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "src/main.go")
		require.NoError(t, err)
		require.Equal(t, "package main\n\nfunc main() {}\n", file.Contents)
	})

	t.Run("NotInDiff", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffLocalFile(ctx, chat.ID, repoRoot, "unchanged.txt")
		sdkErr := requireSDKError(t, err, http.StatusNotFound)
		require.Equal(t, codersdk.ChatDiffFileNotInDiffMessage, sdkErr.Message)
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
		require.Equal(t, codersdk.ChatGitWatchWorkspaceNotFoundMessage, sdkErr.Message)
	})
}
