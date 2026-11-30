package agentgit_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agentgit"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// readChangedFile calls the agent's changed file route and returns the
// status and the contents of a 200 response.
func readChangedFile(t *testing.T, srv *httptest.Server, chatID, repoRoot, path string) (int, string) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	query := url.Values{"chat_id": {chatID}, "repo_root": {repoRoot}, "path": {path}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/file?"+query.Encode(), nil)
	require.NoError(t, err)
	res, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, ""
	}
	var file codersdk.ChatDiffFileContents
	require.NoError(t, json.NewDecoder(res.Body).Decode(&file))
	return res.StatusCode, file.Contents
}

func writeFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600))
}

func TestReadChangedFile(t *testing.T) {
	t.Parallel()

	repoDir := initTestRepo(t)
	otherRepo := initTestRepo(t)
	writeFile(t, otherRepo, "README.md", "other\n")

	writeFile(t, repoDir, ".gitignore", "ignored.txt\n")
	writeFile(t, repoDir, "unchanged.txt", "same\n")
	writeFile(t, repoDir, "deleted.txt", "gone\n")
	writeFile(t, repoDir, "old.txt", "moved\n")
	writeFile(t, repoDir, "crlf.txt", "one\r\ntwo\r\n")
	gitCmd(t, repoDir, "-c", "core.autocrlf=false", "add", ".")
	gitCmd(t, repoDir, "commit", "-m", "files")

	writeFile(t, repoDir, "README.md", "# Test\nmore\n")
	writeFile(t, repoDir, "src/new.go", "package main\n")
	writeFile(t, repoDir, "ignored.txt", "secret\n")
	writeFile(t, repoDir, "no-eol.txt", "x\ny")
	writeFile(t, repoDir, "crlf.txt", "one\r\nTWO\r\n")
	writeFile(t, repoDir, "binary.bin", "a\x00b")
	require.NoError(t, os.Remove(filepath.Join(repoDir, "deleted.txt")))
	gitCmd(t, repoDir, "mv", "old.txt", "renamed.txt")
	writeFile(t, repoDir, "large.txt", strings.Repeat("a", int(codersdk.ChatDiffFileMaxSize)+1))

	ps := agentgit.NewPathStore()
	chatID := uuid.New()
	ps.AddPaths([]uuid.UUID{chatID}, []string{filepath.Join(repoDir, "README.md")})
	ps.AddPaths([]uuid.UUID{uuid.New()}, []string{filepath.Join(otherRepo, "README.md")})

	srv := httptest.NewServer(agentgit.NewAPI(slogtest.Make(t, nil), ps).Routes())
	t.Cleanup(srv.Close)

	served := map[string]string{
		"README.md":   "# Test\nmore\n",
		"src/new.go":  "package main\n",
		"renamed.txt": "moved\n",
		"no-eol.txt":  "x\ny",
		// The committed file has CRLF line endings, and git prints them.
		"crlf.txt": "one\r\nTWO\r\n",
	}
	for path, want := range served {
		t.Run("Served/"+path, func(t *testing.T) {
			t.Parallel()
			status, contents := readChangedFile(t, srv, chatID.String(), repoDir, filepath.FromSlash(path))
			require.Equal(t, http.StatusOK, status)
			require.Equal(t, want, contents)
		})
	}

	refused := []struct {
		name     string
		chatID   string
		repoRoot string
		path     string
		status   int
	}{
		{"Unchanged", chatID.String(), repoDir, "unchanged.txt", http.StatusForbidden},
		{"Ignored", chatID.String(), repoDir, "ignored.txt", http.StatusForbidden},
		{"Deleted", chatID.String(), repoDir, "deleted.txt", http.StatusForbidden},
		{"Glob", chatID.String(), repoDir, "*.md", http.StatusForbidden},
		{"OtherChat", uuid.NewString(), repoDir, "README.md", http.StatusForbidden},
		{"RepoNotWatched", chatID.String(), otherRepo, "README.md", http.StatusForbidden},
		{"Missing", chatID.String(), repoDir, "missing.txt", http.StatusForbidden},
		{"ParentDir", chatID.String(), filepath.Join(repoDir, "src"), "../README.md", http.StatusBadRequest},
		{"RelativeRoot", chatID.String(), "repo", "README.md", http.StatusBadRequest},
		{"InvalidChatID", "chat", repoDir, "README.md", http.StatusBadRequest},
		{"Binary", chatID.String(), repoDir, "binary.bin", http.StatusUnprocessableEntity},
		{"TooLarge", chatID.String(), repoDir, "large.txt", http.StatusRequestEntityTooLarge},
	}
	for _, tc := range refused {
		t.Run("Refused/"+tc.name, func(t *testing.T) {
			t.Parallel()
			status, _ := readChangedFile(t, srv, tc.chatID, tc.repoRoot, tc.path)
			require.Equal(t, tc.status, status)
		})
	}
}

// Pathspec magic would make "f[x].txt" also match "fx.txt".
func TestReadChangedFileLiteralPathspec(t *testing.T) {
	t.Parallel()

	repoDir := initTestRepo(t)
	writeFile(t, repoDir, "f[x].txt", "bracket\n")
	writeFile(t, repoDir, "fx.txt", "plain\n")
	gitCmd(t, repoDir, "add", ".")
	gitCmd(t, repoDir, "commit", "-m", "files")
	writeFile(t, repoDir, "f[x].txt", "bracket changed\n")
	writeFile(t, repoDir, "fx.txt", "plain changed\n")

	ps := agentgit.NewPathStore()
	chatID := uuid.New()
	ps.AddPaths([]uuid.UUID{chatID}, []string{filepath.Join(repoDir, "fx.txt")})
	srv := httptest.NewServer(agentgit.NewAPI(slogtest.Make(t, nil), ps).Routes())
	t.Cleanup(srv.Close)

	status, contents := readChangedFile(t, srv, chatID.String(), repoDir, "f[x].txt")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "bracket changed\n", contents)
}

// A chat that only touched a nested repository cannot read files of the
// repository around it.
func TestReadChangedFileNestedRepo(t *testing.T) {
	t.Parallel()

	outer := initTestRepo(t)
	inner := filepath.Join(outer, "inner")
	require.NoError(t, os.Mkdir(inner, 0o755))
	gitCmd(t, inner, "init")
	writeFile(t, outer, "README.md", "changed\n")
	writeFile(t, inner, "file.txt", "inner\n")

	ps := agentgit.NewPathStore()
	chatID := uuid.New()
	ps.AddPaths([]uuid.UUID{chatID}, []string{filepath.Join(inner, "file.txt")})
	srv := httptest.NewServer(agentgit.NewAPI(slogtest.Make(t, nil), ps).Routes())
	t.Cleanup(srv.Close)

	status, _ := readChangedFile(t, srv, chatID.String(), outer, "README.md")
	require.Equal(t, http.StatusForbidden, status)
	status, contents := readChangedFile(t, srv, chatID.String(), inner, "file.txt")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "inner\n", contents)
}

// With core.autocrlf, git strips CR from the diff. The contents must match
// the diff, not the bytes on disk.
func TestReadChangedFileAutoCRLF(t *testing.T) {
	t.Parallel()

	repoDir := initTestRepo(t)
	gitCmd(t, repoDir, "config", "core.autocrlf", "true")
	writeFile(t, repoDir, "README.md", "# Test\r\nmore\r\n")
	writeFile(t, repoDir, "new.txt", "x\r\ny\r\n")

	ps := agentgit.NewPathStore()
	chatID := uuid.New()
	ps.AddPaths([]uuid.UUID{chatID}, []string{filepath.Join(repoDir, "README.md")})
	srv := httptest.NewServer(agentgit.NewAPI(slogtest.Make(t, nil), ps).Routes())
	t.Cleanup(srv.Close)

	h := agentgit.NewHandler(slogtest.Make(t, nil))
	h.Subscribe([]string{filepath.Join(repoDir, "README.md")})
	msg := h.Scan(testutil.Context(t, testutil.WaitLong))
	require.NotNil(t, msg)
	require.Len(t, msg.Repositories, 1)
	require.NotContains(t, msg.Repositories[0].UnifiedDiff, "\r")

	for path, want := range map[string]string{"README.md": "# Test\nmore\n", "new.txt": "x\ny\n"} {
		status, contents := readChangedFile(t, srv, chatID.String(), repoDir, path)
		require.Equal(t, http.StatusOK, status, path)
		require.Equal(t, want, contents, path)
	}
}
