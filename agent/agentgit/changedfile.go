package agentgit

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
)

const (
	// changedFileDiffContext is the -U value for single-file diffs. It
	// exceeds the line count of any file within ChatDiffFileMaxSize,
	// so git prints the whole new side in one hunk.
	changedFileDiffContext = 2 * codersdk.ChatDiffFileMaxSize
	// changedFileMaxDiffBytes bounds the memory of a single-file diff.
	// The diff holds the old side too, which may be much larger than
	// the new side, and line prefixes double the size of a file of
	// empty lines.
	changedFileMaxDiffBytes = 16 * codersdk.ChatDiffFileMaxSize
	// gitWaitDelay bounds the wait for git's output pipes after git
	// exits or is killed, in case a git wrapper left a child holding them.
	gitWaitDelay = 5 * time.Second
)

// changedFileError is an expected read failure. The route writes its
// status and response as is.
type changedFileError struct {
	status   int
	response codersdk.Response
}

func (e *changedFileError) Error() string {
	return e.response.Message
}

func notInDiffError() *changedFileError {
	return &changedFileError{
		status:   http.StatusForbidden,
		response: codersdk.Response{Message: codersdk.ChatDiffFileNotInDiffMessage},
	}
}

func fileTooLargeError() *changedFileError {
	return &changedFileError{
		status: http.StatusRequestEntityTooLarge,
		response: codersdk.Response{
			Message: codersdk.ChatDiffFileTooLargeMessage,
			Detail:  codersdk.ChatDiffFileTooLargeDetail(),
		},
	}
}

func diffTooLargeError() *changedFileError {
	return &changedFileError{
		status: http.StatusRequestEntityTooLarge,
		response: codersdk.Response{
			Message: "File's diff is too large to expand.",
			Detail:  fmt.Sprintf("Diffs larger than %d MiB cannot load hidden context lines.", changedFileMaxDiffBytes>>20),
		},
	}
}

// readChangedFile returns the new side of the diff of path, relative to
// repoRoot, as the git watch reports it for chatID. The repository must
// hold a path the chat touched, and path must be modified or added
// relative to HEAD. Untracked files are new files that clients show in
// full, so they are not served. The contents come from git's own diff,
// so clean filters and line ending conversion match the watched diff.
func (a *API) readChangedFile(ctx context.Context, chatID uuid.UUID, repoRoot, path string) (string, error) {
	if !filepath.IsAbs(repoRoot) || filepath.Clean(repoRoot) != repoRoot {
		return "", &changedFileError{
			status:   http.StatusBadRequest,
			response: codersdk.Response{Message: "Repository root must be an absolute, clean path."},
		}
	}
	if !filepath.IsLocal(path) {
		return "", &changedFileError{
			status:   http.StatusBadRequest,
			response: codersdk.Response{Message: "Path must be relative to the repository root and stay inside it."},
		}
	}
	if !a.chatWatchesRepo(chatID, repoRoot) {
		return "", notInDiffError()
	}

	gitPath := filepath.ToSlash(path)
	inDiff, err := a.diffContains(ctx, repoRoot, gitPath)
	if err != nil {
		return "", err
	}
	if !inDiff {
		return "", notInDiffError()
	}
	args := append([]string{"diff", "HEAD"}, pinnedDiffArgs...)
	args = append(args, "-U"+strconv.FormatInt(changedFileDiffContext, 10), "--", gitPath)
	out, err := a.runDiffCapped(ctx, repoRoot, args...)
	if err != nil {
		return "", err
	}
	return newSideFromDiff(out)
}

// chatWatchesRepo reports whether a path the chat touched resolves to
// repoRoot, the condition under which the git watch reports the repo.
func (a *API) chatWatchesRepo(chatID uuid.UUID, repoRoot string) bool {
	if a.pathStore == nil {
		return false
	}
	prefix := repoRoot
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	for _, p := range a.pathStore.GetPaths(chatID) {
		// repoRoot comes from findRepoRoot, which resolves symlinks.
		p = resolveSymlinks(filepath.Clean(p))
		if p != repoRoot && !strings.HasPrefix(p, prefix) {
			continue
		}
		if root, err := findRepoRoot(a.execer, a.gitBin, p); err == nil && root == repoRoot {
			return true
		}
	}
	return false
}

// resolveSymlinks resolves symlinks in the closest existing ancestor of
// p, since the chat may have deleted the path, and keeps the rest of p.
func resolveSymlinks(p string) string {
	var missing []string
	for dir := p; ; {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(append([]string{resolved}, missing...)...)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return p
		}
		missing = append([]string{filepath.Base(dir)}, missing...)
		dir = parent
	}
}

// diffContains reports whether gitPath is modified or added relative to
// HEAD.
func (a *API) diffContains(ctx context.Context, repoRoot, gitPath string) (bool, error) {
	cmd := a.git(ctx, repoRoot, "diff", "HEAD", "--name-only", "-z", "--no-ext-diff", "--diff-filter=d")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// Without commits the watched diff holds only untracked files.
		// HEAD is checked only here to save a git call per read.
		if a.git(ctx, repoRoot, "rev-parse", "--verify", "--quiet", "HEAD").Run() != nil {
			return false, nil
		}
		return false, xerrors.Errorf("list changed files: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	for len(out) > 0 {
		var name []byte
		name, out, _ = bytes.Cut(out, []byte{0})
		if string(name) == gitPath {
			return true, nil
		}
	}
	return false, nil
}

func (a *API) git(ctx context.Context, repoRoot string, args ...string) *exec.Cmd {
	return a.execer.CommandContext(ctx, a.gitBin, append([]string{"--literal-pathspecs", "-C", repoRoot}, args...)...)
}

// runDiffCapped runs git diff and returns its output. It stops git and
// fails once the output exceeds changedFileMaxDiffBytes.
func (a *API) runDiffCapped(ctx context.Context, repoRoot string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := a.git(ctx, repoRoot, args...)
	stdout := &cappedWriter{limit: changedFileMaxDiffBytes, onExceed: cancel}
	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = gitWaitDelay
	err := cmd.Run()
	if stdout.exceeded {
		return nil, diffTooLargeError()
	}
	if err != nil {
		return nil, xerrors.Errorf("git diff: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.buf.Bytes(), nil
}

// cappedWriter keeps up to limit bytes and fails the write that would
// exceed them. exec then closes the pipe, so the writer stops on SIGPIPE
// even if onExceed killed only a wrapper around it.
type cappedWriter struct {
	buf      bytes.Buffer
	limit    int64
	exceeded bool
	onExceed func()
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if int64(w.buf.Len()+len(p)) > w.limit {
		w.exceeded = true
		w.onExceed()
		return 0, xerrors.New("output exceeds limit")
	}
	return w.buf.Write(p)
}

// newSideFromDiff rebuilds the new file from a single-file unified diff
// with full context. It keeps line endings as git prints them.
func newSideFromDiff(diff []byte) (string, error) {
	var (
		contents []byte
		inHunk   bool
		// sawHunk and newFile tell an empty new file apart from a
		// change without content, such as a mode change.
		sawHunk     bool
		newFile     bool
		prevNewSide bool
	)
	for line := range bytes.Lines(diff) {
		line = bytes.TrimSuffix(line, []byte("\n"))
		if !inHunk {
			switch {
			case bytes.HasPrefix(line, []byte("Binary files ")), bytes.HasPrefix(line, []byte("GIT binary patch")):
				return "", &changedFileError{
					status:   http.StatusUnprocessableEntity,
					response: codersdk.Response{Message: "Binary files cannot be expanded."},
				}
			case bytes.HasPrefix(line, []byte("new file mode ")):
				newFile = true
			case bytes.HasPrefix(line, []byte("@@ ")):
				inHunk = true
				sawHunk = true
			}
			continue
		}
		switch {
		// diff.suppressBlankEmpty prints empty context lines without
		// the leading space.
		case len(line) == 0:
			contents = append(contents, '\n')
			prevNewSide = true
		case line[0] == ' ' || line[0] == '+':
			contents = append(contents, line[1:]...)
			contents = append(contents, '\n')
			prevNewSide = true
		case line[0] == '\\':
			// "\ No newline at end of file" applies to the line before it.
			if prevNewSide {
				contents = contents[:len(contents)-1]
			}
			prevNewSide = false
		case line[0] == '-', bytes.HasPrefix(line, []byte("@@ ")):
			prevNewSide = false
		default:
			// A typechange prints a deletion and then an addition of the
			// same path. The addition holds the new side.
			inHunk = false
			newFile = false
			prevNewSide = false
			contents = contents[:0]
		}
		// Allow one byte of slack for a newline that a following
		// "\ No newline at end of file" removes.
		if int64(len(contents)) > codersdk.ChatDiffFileMaxSize+1 {
			return "", fileTooLargeError()
		}
	}
	if int64(len(contents)) > codersdk.ChatDiffFileMaxSize {
		return "", fileTooLargeError()
	}
	if !sawHunk && !newFile {
		return "", &changedFileError{
			status:   http.StatusUnprocessableEntity,
			response: codersdk.Response{Message: "File has no content changes to expand."},
		}
	}
	return string(contents), nil
}
