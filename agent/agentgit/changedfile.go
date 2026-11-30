package agentgit

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
)

const (
	// changedFileDiffContext is the -U value for single-file diffs. It
	// exceeds the line count of any file within ChatDiffFileMaxSize,
	// so git prints the whole new side in one hunk.
	changedFileDiffContext = 2 * codersdk.ChatDiffFileMaxSize
	// changedFileMaxDiffBytes bounds the single-file diff output. The
	// output holds the old side too, and line prefixes double the size
	// of a file of empty lines.
	changedFileMaxDiffBytes = 4 * codersdk.ChatDiffFileMaxSize
)

// changedFileError is a failed changed file read with its HTTP status.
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
		response: codersdk.Response{Message: "File is not part of the chat's diff."},
	}
}

// readChangedFile returns the new side of the diff of path, relative to
// repoRoot, as the git watch reports it for chatID. The repository must
// hold a path the chat touched, and path must be modified, added, or
// untracked. The contents come from git's own diff, so clean filters
// and line ending conversion match the watched diff.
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

	hasCommits := a.git(ctx, repoRoot, "rev-parse", "HEAD").Run() == nil
	gitPath := filepath.ToSlash(path)
	var args, pathArgs []string
	switch {
	case hasCommits && a.listContains(ctx, repoRoot, gitPath, "diff", "HEAD", "--name-only", "-z", "--no-ext-diff", "--diff-filter=d"):
		args = []string{"diff", "HEAD"}
		pathArgs = []string{gitPath}
	case a.listContains(ctx, repoRoot, gitPath, "ls-files", "--others", "--exclude-standard", "-z"):
		// Matches the watched diff of an untracked file.
		args = []string{"diff", "--no-index"}
		pathArgs = []string{"/dev/null", gitPath}
	default:
		return "", notInDiffError()
	}
	args = append(args, pinnedDiffArgs...)
	args = append(args, "-U"+strconv.FormatInt(changedFileDiffContext, 10), "--")
	args = append(args, pathArgs...)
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
		p = filepath.Clean(p)
		if p != repoRoot && !strings.HasPrefix(p, prefix) {
			continue
		}
		if root, err := findRepoRoot(a.execer, a.gitBin, p); err == nil && root == repoRoot {
			return true
		}
	}
	return false
}

// listContains runs a git command that prints NUL separated paths and
// reports whether gitPath is one of them.
func (a *API) listContains(ctx context.Context, repoRoot, gitPath string, args ...string) bool {
	out, err := a.git(ctx, repoRoot, args...).Output()
	if err != nil {
		return false
	}
	return slices.Contains(strings.Split(string(out), "\x00"), gitPath)
}

func (a *API) git(ctx context.Context, repoRoot string, args ...string) *exec.Cmd {
	return a.execer.CommandContext(ctx, a.gitBin, append([]string{"--literal-pathspecs", "-C", repoRoot}, args...)...)
}

// runDiffCapped runs git diff and returns its output, failing once the
// output exceeds changedFileMaxDiffBytes.
func (a *API) runDiffCapped(ctx context.Context, repoRoot string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := a.git(ctx, repoRoot, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, xerrors.Errorf("stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, xerrors.Errorf("start git diff: %w", err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, changedFileMaxDiffBytes+1))
	tooLarge := int64(len(out)) > changedFileMaxDiffBytes
	if tooLarge {
		// Stop git instead of waiting for the rest of its output.
		cancel()
	}
	waitErr := cmd.Wait()
	if tooLarge {
		return nil, fileTooLargeError()
	}
	if readErr != nil {
		return nil, xerrors.Errorf("read git diff: %w", readErr)
	}
	// git diff --no-index exits with 1 when the files differ.
	var exitErr *exec.ExitError
	if waitErr != nil && (!xerrors.As(waitErr, &exitErr) || exitErr.ExitCode() != 1) {
		return nil, xerrors.Errorf("git diff: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func fileTooLargeError() *changedFileError {
	return &changedFileError{
		status: http.StatusRequestEntityTooLarge,
		response: codersdk.Response{
			Message: "File is too large to expand.",
			Detail:  "Files larger than 1 MiB cannot load hidden context lines.",
		},
	}
}

// newSideFromDiff rebuilds the new file from a single-file unified diff
// with full context. It keeps line endings as git prints them.
func newSideFromDiff(diff []byte) (string, error) {
	var (
		contents []byte
		inHunk   bool
		// sawHunk and newFile tell an empty new file apart from a
		// change without content, such as a mode change.
		sawHunk bool
		newFile bool
		// prevNewSide reports whether the previous line belongs to the
		// new side.
		prevNewSide bool
	)
	lines := bytes.Split(diff, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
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
