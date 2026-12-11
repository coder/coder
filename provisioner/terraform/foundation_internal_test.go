package terraform

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/provisionersdk/tfpath"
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
