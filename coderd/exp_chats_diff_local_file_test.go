package coderd_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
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

	const lf = "hunk\n1\n2\n3\n4\nnew tail\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "crlf.txt"), []byte(crlf), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repoRoot, "invalid.txt"), []byte{0xff}, 0o600))
	// Object IDs are from git hash-object in SHA-1 and SHA-256 repositories.
	const sha256ID = "35f5bbae8301b876c6b1f4864c53e90cf34a0033df742078403dc27cb1ac4669"
	for _, tc := range []struct {
		name, path, objectID, want string
		status                     int
	}{
		{"RawCRLF", "crlf.txt", "137844cd70839ce7084bb9947804c11124290a67", crlf, http.StatusOK},
		{"NormalizedSHA1Prefix", "crlf.txt", "6436b80", lf, http.StatusOK},
		{"NormalizedSHA256", "crlf.txt", sha256ID, lf, http.StatusOK},
		{"AmbiguousSHA256Prefix", "crlf.txt", sha256ID[:40], lf, http.StatusOK},
		{"ChangedOutsideHunk", "crlf.txt", "596172e8307d20edcd9f29102d15820f934d3a08", "", http.StatusPreconditionFailed},
		{"InvalidUTF8", "invalid.txt", "ce542efaa5124a0437f0c4db329d7ec4b7ba70a7", "", http.StatusUnprocessableEntity},
		{"MalformedID", "crlf.txt", "6436B80", "", http.StatusBadRequest},
		{"EmptyID", "crlf.txt", "", "", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			res, err := client.Request(ctx, http.MethodGet, "/api/v2/chats/"+chat.ID.String()+"/diff/local-file?object_id="+url.QueryEscape(tc.objectID), nil,
				codersdk.WithQueryParam("repo_root", repoRoot), codersdk.WithQueryParam("path", tc.path))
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

	for _, tc := range []struct {
		name, root, path, contents, message string
		size, status                        int
	}{
		{name: "Success", root: repoRoot, path: "src/main.go", contents: "package main\n\nfunc main() {}\n"},
		{name: "NotFound", root: repoRoot, path: "missing.txt", status: http.StatusNotFound, message: "File not found in the workspace."},
		{name: "PathEscapesRoot", root: filepath.Join(repoRoot, "src"), path: filepath.Join(repoRoot, "large.txt"), status: http.StatusBadRequest},
		{name: "MissingPath", root: repoRoot, status: http.StatusBadRequest},
		{name: "MaxSize", root: repoRoot, path: "max.txt", size: int(codersdk.ChatDiffFileMaxSize)},
		{name: "TooLarge", root: repoRoot, path: "large.txt", status: http.StatusRequestEntityTooLarge},
		{name: "InvalidUTF8WithoutID", root: repoRoot, path: "invalid.txt", status: http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			file, err := client.GetChatDiffLocalFile(ctx, chat.ID, tc.root, tc.path)
			if tc.status != 0 {
				sdkErr := requireSDKError(t, err, tc.status)
				if tc.message != "" {
					require.Equal(t, tc.message, sdkErr.Message)
				}
				return
			}
			require.NoError(t, err)
			if tc.size != 0 {
				require.Len(t, file.Contents, tc.size)
			} else {
				require.Equal(t, tc.contents, file.Contents)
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

		_, err = client.GetChatDiffLocalFile(ctx, unboundChat.ID, repoRoot, "src/main.go")
		sdkErr := requireSDKError(t, err, http.StatusBadRequest)
		require.Equal(t, "Chat has no workspace to read files from.", sdkErr.Message)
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
