package terraform

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/provisionersdk/tfpath"
	"github.com/coder/coder/v2/testutil"
)

// The text of an error of a foundation session names no directory of the
// host: neither in the path of a file of the session, nor where the path is
// the directory of the session itself.
func TestFoundationError(t *testing.T) {
	t.Parallel()

	files := tfpath.Session(filepath.Join(string(filepath.Separator), "var", "cache", "coder"), "0123")
	dir := files.WorkDirectory()

	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{
			name: "FileOfTheSession",
			err:  xerrors.Errorf("remove statefile %s: remove %s: directory not empty", files.StateFilePath(), files.StateFilePath()),
			want: "remove statefile terraform.tfstate: remove terraform.tfstate: directory not empty",
		},
		{
			name: "DirectoryOfTheSession",
			err:  xerrors.Errorf("read directory %s: open %s: permission denied", dir, dir),
			want: "read directory .: open .: permission denied",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, foundationError(files, tc.err))
		})
	}
}

// The state file of a foundation session is read through one descriptor, as
// a regular file of a bounded size, and the call does not wait for what is
// at the path. A look takes the file as whole when it is absent or holds a
// JSON object.
func TestFoundationStateFile(t *testing.T) {
	t.Parallel()

	const limit = 64
	state := `{"version": 4, "serial": 1}` + "\n"
	file := func(content string) func(*testing.T, string) {
		return func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		}
	}

	for _, tc := range []struct {
		name string
		// place puts what the case is about at the path.
		place func(t *testing.T, path string)
		// unix is set for what the open treats in its own way on Unix.
		unix        bool
		wantContent string
		wantErr     error
		// wantErrText is the whole text of the error.
		wantErrText string
		wantWhole   bool
	}{
		{name: "WholeState", place: file(state), wantContent: state, wantWhole: true},
		{name: "Absent", place: func(*testing.T, string) {}, wantErr: fs.ErrNotExist, wantWhole: true},
		{name: "EmptyFile", place: file("")},
		{name: "PartOfAState", place: file(`{"version": 4,`), wantContent: `{"version": 4,`},
		{name: "PartThatEndsAnObject", place: file(`{"version": 4, "outputs": {}`), wantContent: `{"version": 4, "outputs": {}`},
		{name: "JSONThatIsNoObject", place: file("[1]"), wantContent: "[1]"},
		{
			name: "FIFO",
			unix: true,
			place: func(t *testing.T, path string) {
				require.NoError(t, exec.Command("mkfifo", path).Run())
			},
			wantErr: errStateFileNotRegular,
		},
		{
			name: "LinkToAState",
			unix: true,
			place: func(t *testing.T, path string) {
				target := filepath.Join(t.TempDir(), "state.json")
				require.NoError(t, os.WriteFile(target, []byte(state), 0o600))
				require.NoError(t, os.Symlink(target, path))
			},
			wantErr: errStateFileNotRegular,
		},
		{
			name: "Directory",
			place: func(t *testing.T, path string) {
				require.NoError(t, os.Mkdir(path, 0o700))
			},
			wantErr: errStateFileNotRegular,
		},
		{
			// A file that is not read does not hold a kill back.
			name:        "OneByteOverTheLimit",
			place:       file(`{"a": "` + strings.Repeat("x", limit+1-len(`{"a": ""}`)) + `"}`),
			wantErr:     errStateFileTooLarge,
			wantErrText: "the state file is too large: the limit is 64 bytes",
			wantWhole:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.unix && runtime.GOOS == "windows" {
				t.Skip("The open has no flags on Windows.")
			}
			path := filepath.Join(t.TempDir(), "terraform.tfstate")
			tc.place(t, path)

			type result struct {
				content []byte
				err     error
				whole   bool
			}
			done := make(chan result, 1)
			go func() {
				content, err := readFoundationStateFile(path, limit)
				done <- result{content: content, err: err, whole: foundationStateFileWhole(path, limit)}
			}()
			got := testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, done)

			if tc.wantErr != nil {
				require.ErrorIs(t, got.err, tc.wantErr)
				if tc.wantErrText != "" {
					require.EqualError(t, got.err, tc.wantErrText)
				}
				require.Empty(t, got.content)
			} else {
				require.NoError(t, got.err)
				require.Equal(t, tc.wantContent, string(got.content))
			}
			require.Equal(t, tc.wantWhole, got.whole)
		})
	}
}

// A state file that grew after the look at its size is read to its end, and
// is too large when it grew past the limit.
func Test_readStateFile_Grown(t *testing.T) {
	t.Parallel()

	const limit = 64
	for _, tc := range []struct {
		name string
		// grownBy is the number of bytes that the file gets after the
		// look at its size.
		grownBy int
		wantErr error
	}{
		{name: "WithinTheLimit", grownBy: 16},
		{name: "ToTheLimit", grownBy: limit - 8},
		{name: "PastTheLimit", grownBy: limit - 7, wantErr: errStateFileTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "terraform.tfstate")
			before := strings.Repeat("a", 8)
			require.NoError(t, os.WriteFile(path, []byte(before), 0o600))
			file, info, err := openFoundationStateFile(path)
			require.NoError(t, err)
			defer file.Close()

			added := strings.Repeat("b", tc.grownBy)
			writer, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
			require.NoError(t, err)
			_, err = writer.WriteString(added)
			require.NoError(t, err)
			require.NoError(t, writer.Close())

			content, err := readStateFile(file, info, limit)

			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Empty(t, content)
				return
			}
			require.NoError(t, err)
			require.Equal(t, before+added, string(content))
		})
	}
}

// After a kill, the bytes of the state file are the state only when they
// are not empty, end an object and are valid JSON.
func Test_stateAfterKill(t *testing.T) {
	t.Parallel()

	require.False(t, stateAfterKill(nil))
	require.False(t, stateAfterKill([]byte(`{"version": 4,`)))
	require.False(t, stateAfterKill([]byte("[1]")))
	require.True(t, stateAfterKill([]byte(`{"version": 4, "serial": 1}`)))
}
