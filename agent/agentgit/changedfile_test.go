package agentgit_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/agent/agentgit"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// readChangedFile calls the agent's changed file route and returns the
// status and either the contents of a 200 response or the error message.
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
		var errRes codersdk.Response
		require.NoError(t, json.NewDecoder(res.Body).Decode(&errRes))
		return res.StatusCode, errRes.Message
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

	// Git prints empty context lines without the leading space.
	gitCmd(t, repoDir, "config", "diff.suppressBlankEmpty", "true")
	writeFile(t, repoDir, ".gitignore", "ignored.txt\n")
	writeFile(t, repoDir, "unchanged.txt", "same\n")
	writeFile(t, repoDir, "deleted.txt", "gone\n")
	writeFile(t, repoDir, "old.txt", "moved\n")
	writeFile(t, repoDir, "crlf.txt", "one\r\ntwo\r\n")
	writeFile(t, repoDir, "blank-lines.txt", "a\n\nb\n\nc\n")
	writeFile(t, repoDir, "eol-added.txt", "a\nb")
	writeFile(t, repoDir, "mode.txt", "mode\n")
	writeFile(t, repoDir, "shrunk.txt", strings.Repeat("a\n", 5*int(codersdk.ChatDiffFileMaxSize)/2))
	gitCmd(t, repoDir, "-c", "core.autocrlf=false", "add", ".")
	gitCmd(t, repoDir, "commit", "-m", "files")

	writeFile(t, repoDir, "README.md", "# Test\nmore\n")
	writeFile(t, repoDir, "src/new.go", "package main\n")
	writeFile(t, repoDir, "empty.txt", "")
	gitCmd(t, repoDir, "add", "src/new.go", "empty.txt")
	writeFile(t, repoDir, "untracked.txt", "untracked\n")
	writeFile(t, repoDir, "ignored.txt", "secret\n")
	writeFile(t, repoDir, "no-eol.txt", "x\ny")
	gitCmd(t, repoDir, "add", "no-eol.txt")
	writeFile(t, repoDir, "crlf.txt", "one\r\nTWO\r\n")
	writeFile(t, repoDir, "blank-lines.txt", "a\n\nb\n\nC\n")
	writeFile(t, repoDir, "eol-added.txt", "a\nb\nc\n")
	require.NoError(t, os.Chmod(filepath.Join(repoDir, "mode.txt"), 0o700))
	// Git reads the mode from the index when core.fileMode is off.
	gitCmd(t, repoDir, "update-index", "--chmod=+x", "mode.txt")
	// The old side exceeds ChatDiffFileMaxSize, the new side does not.
	writeFile(t, repoDir, "shrunk.txt", "small\n")
	writeFile(t, repoDir, "binary.bin", "a\x00b")
	gitCmd(t, repoDir, "add", "binary.bin")
	require.NoError(t, os.Remove(filepath.Join(repoDir, "deleted.txt")))
	gitCmd(t, repoDir, "mv", "old.txt", "renamed.txt")
	writeFile(t, repoDir, "large.txt", strings.Repeat("a", int(codersdk.ChatDiffFileMaxSize)+1))
	// Checked here rather than through coderd: a 1 MiB body over the test
	// tailnet occasionally stalls.
	writeFile(t, repoDir, "max.txt", strings.Repeat("a", int(codersdk.ChatDiffFileMaxSize)))
	gitCmd(t, repoDir, "add", "large.txt", "max.txt")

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
		"empty.txt":   "",
		"shrunk.txt":  "small\n",
		"max.txt":     strings.Repeat("a", int(codersdk.ChatDiffFileMaxSize)),
		// The old side ends without a newline.
		"eol-added.txt":   "a\nb\nc\n",
		"blank-lines.txt": "a\n\nb\n\nC\n",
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
		{"Untracked", chatID.String(), repoDir, "untracked.txt", http.StatusForbidden},
		{"ModeOnly", chatID.String(), repoDir, "mode.txt", http.StatusUnprocessableEntity},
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
	writeFile(t, inner, "file.txt", "inner\n")
	gitCmd(t, inner, "add", "file.txt")
	gitCmd(t, inner, "commit", "-m", "inner")
	writeFile(t, outer, "README.md", "changed\n")
	writeFile(t, inner, "file.txt", "inner changed\n")

	ps := agentgit.NewPathStore()
	chatID := uuid.New()
	ps.AddPaths([]uuid.UUID{chatID}, []string{filepath.Join(inner, "file.txt")})
	srv := httptest.NewServer(agentgit.NewAPI(slogtest.Make(t, nil), ps).Routes())
	t.Cleanup(srv.Close)

	status, _ := readChangedFile(t, srv, chatID.String(), outer, "README.md")
	require.Equal(t, http.StatusForbidden, status)
	status, contents := readChangedFile(t, srv, chatID.String(), inner, "file.txt")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "inner changed\n", contents)
}

// With core.autocrlf, git strips CR from the diff. The contents must match
// the diff, not the bytes on disk.
func TestReadChangedFileAutoCRLF(t *testing.T) {
	t.Parallel()

	repoDir := initTestRepo(t)
	gitCmd(t, repoDir, "config", "core.autocrlf", "true")
	writeFile(t, repoDir, "README.md", "# Test\r\nmore\r\n")
	writeFile(t, repoDir, "new.txt", "x\r\ny\r\n")
	gitCmd(t, repoDir, "add", "new.txt")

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

// A typechange prints the old symlink's deletion before the new file.
func TestReadChangedFileTypeChange(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}

	repoDir := initTestRepo(t)
	require.NoError(t, os.Symlink("README.md", filepath.Join(repoDir, "link")))
	gitCmd(t, repoDir, "add", "link")
	gitCmd(t, repoDir, "commit", "-m", "link")
	require.NoError(t, os.Remove(filepath.Join(repoDir, "link")))
	writeFile(t, repoDir, "link", "real\n")

	ps := agentgit.NewPathStore()
	chatID := uuid.New()
	ps.AddPaths([]uuid.UUID{chatID}, []string{filepath.Join(repoDir, "link")})
	srv := httptest.NewServer(agentgit.NewAPI(slogtest.Make(t, nil), ps).Routes())
	t.Cleanup(srv.Close)

	status, contents := readChangedFile(t, srv, chatID.String(), repoDir, "link")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "real\n", contents)
}

// The chat may reach the repository through a symlink, while the git
// watch reports the resolved repository root.
func TestReadChangedFileSymlinkedRepo(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}

	repoDir := initTestRepo(t)
	writeFile(t, repoDir, "README.md", "changed\n")
	link := filepath.Join(testutil.TempDirResolved(t), "link")
	require.NoError(t, os.Symlink(repoDir, link))

	ps := agentgit.NewPathStore()
	chatID := uuid.New()
	ps.AddPaths([]uuid.UUID{chatID}, []string{filepath.Join(link, "README.md")})
	srv := httptest.NewServer(agentgit.NewAPI(slogtest.Make(t, nil), ps).Routes())
	t.Cleanup(srv.Close)

	status, contents := readChangedFile(t, srv, chatID.String(), repoDir, "README.md")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "changed\n", contents)
}

// endlessDiffExecer runs full-context diffs through a wrapper that prints
// endless output and leaves a child holding the output pipes.
type endlessDiffExecer struct {
	agentexec.Execer
}

func (e endlessDiffExecer) CommandContext(ctx context.Context, cmd string, args ...string) *exec.Cmd {
	if !slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "-U") }) {
		return e.Execer.CommandContext(ctx, cmd, args...)
	}
	return e.Execer.CommandContext(ctx, "sh", "-c", "sleep 30 & yes")
}

// An oversized diff fails with its own error, and the read returns even
// when git runs through a wrapper whose child outlives it.
func TestReadChangedFileDiffTooLarge(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the wrapper needs sh and yes")
	}

	repoDir := initTestRepo(t)
	writeFile(t, repoDir, "README.md", "changed\n")

	ps := agentgit.NewPathStore()
	chatID := uuid.New()
	ps.AddPaths([]uuid.UUID{chatID}, []string{filepath.Join(repoDir, "README.md")})
	api := agentgit.NewAPI(slogtest.Make(t, nil), ps, agentgit.WithExecer(endlessDiffExecer{Execer: agentexec.DefaultExecer}))
	srv := httptest.NewServer(api.Routes())
	t.Cleanup(srv.Close)

	status, message := readChangedFile(t, srv, chatID.String(), repoDir, "README.md")
	require.Equal(t, http.StatusRequestEntityTooLarge, status)
	require.Equal(t, "File's diff is too large to expand.", message)
}
