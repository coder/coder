package agentfiles

import (
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/agent/usershell/usershelltest"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

type testFs struct {
	afero.Fs
}

func newTestFs(base afero.Fs) *testFs {
	return &testFs{
		Fs: base,
	}
}

func (*testFs) Open(name string) (afero.File, error) {
	return nil, os.ErrPermission
}

// readdirCountingFs counts Readdir calls on files it opens.
type readdirCountingFs struct {
	afero.Fs
	readdirCalls *atomic.Int64
}

func (fs readdirCountingFs) Open(name string) (afero.File, error) {
	f, err := fs.Fs.Open(name)
	if err != nil {
		return nil, err
	}
	return readdirCountingFile{File: f, readdirCalls: fs.readdirCalls}, nil
}

type readdirCountingFile struct {
	afero.File
	readdirCalls *atomic.Int64
}

func (f readdirCountingFile) Readdir(count int) ([]os.FileInfo, error) {
	f.readdirCalls.Add(1)
	return f.File.Readdir(count)
}

func (f readdirCountingFile) Readdirnames(n int) ([]string, error) {
	f.readdirCalls.Add(1)
	return f.File.Readdirnames(n)
}

func TestListFilesWithQueryParam(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	query := workspacesdk.LSRequest{}
	_, err := listFiles(fs, nil, "not-relative", query)
	require.Error(t, err)
	require.Contains(t, err.Error(), "must be absolute")

	tmpDir := t.TempDir()
	err = fs.MkdirAll(tmpDir, 0o755)
	require.NoError(t, err)

	res, err := listFiles(fs, nil, tmpDir, query)
	require.NoError(t, err)
	require.Len(t, res.Contents, 0)
}

func TestListFilesNonExistentDirectory(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	query := workspacesdk.LSRequest{
		Path:       []string{"idontexist"},
		Relativity: workspacesdk.LSRelativityHome,
	}
	_, err := listFiles(fs, nil, "", query)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestListFilesPermissionDenied(t *testing.T) {
	t.Parallel()

	fs := newTestFs(afero.NewMemMapFs())
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	tmpDir := t.TempDir()

	reposDir := filepath.Join(tmpDir, "repos")
	err = fs.MkdirAll(reposDir, 0o000)
	require.NoError(t, err)

	rel, err := filepath.Rel(home, reposDir)
	require.NoError(t, err)

	query := workspacesdk.LSRequest{
		Path:       pathToArray(rel),
		Relativity: workspacesdk.LSRelativityHome,
	}
	_, err = listFiles(fs, nil, "", query)
	require.ErrorIs(t, err, os.ErrPermission)
}

func TestListFilesNotADirectory(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	tmpDir := t.TempDir()
	err = fs.MkdirAll(tmpDir, 0o755)
	require.NoError(t, err)

	filePath := filepath.Join(tmpDir, "file.txt")
	err = afero.WriteFile(fs, filePath, []byte("content"), 0o600)
	require.NoError(t, err)

	rel, err := filepath.Rel(home, filePath)
	require.NoError(t, err)

	query := workspacesdk.LSRequest{
		Path:       pathToArray(rel),
		Relativity: workspacesdk.LSRelativityHome,
	}
	_, err = listFiles(fs, nil, "", query)
	require.ErrorContains(t, err, "is not a directory")
}

func TestListFilesSuccess(t *testing.T) {
	t.Parallel()

	tc := []struct {
		name       string
		baseFunc   func(t *testing.T) string
		relativity workspacesdk.LSRelativity
	}{
		{
			name: "home",
			baseFunc: func(t *testing.T) string {
				home, err := os.UserHomeDir()
				require.NoError(t, err)
				return home
			},
			relativity: workspacesdk.LSRelativityHome,
		},
		{
			name: "root",
			baseFunc: func(*testing.T) string {
				if runtime.GOOS == "windows" {
					return ""
				}
				return "/"
			},
			relativity: workspacesdk.LSRelativityRoot,
		},
	}

	// nolint:paralleltest // Not since Go v1.22.
	for _, tc := range tc {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fs := afero.NewMemMapFs()
			base := tc.baseFunc(t)
			tmpDir := t.TempDir()

			reposDir := filepath.Join(tmpDir, "repos")
			err := fs.MkdirAll(reposDir, 0o755)
			require.NoError(t, err)

			downloadsDir := filepath.Join(tmpDir, "Downloads")
			err = fs.MkdirAll(downloadsDir, 0o755)
			require.NoError(t, err)

			textFile := filepath.Join(tmpDir, "file.txt")
			err = afero.WriteFile(fs, textFile, []byte("content"), 0o600)
			require.NoError(t, err)

			var queryComponents []string
			// We can't get an absolute path relative to empty string on Windows.
			if runtime.GOOS == "windows" && base == "" {
				queryComponents = pathToArray(tmpDir)
			} else {
				rel, err := filepath.Rel(base, tmpDir)
				require.NoError(t, err)
				queryComponents = pathToArray(rel)
			}

			query := workspacesdk.LSRequest{
				Path:       queryComponents,
				Relativity: tc.relativity,
			}
			resp, err := listFiles(fs, nil, "", query)
			require.NoError(t, err)

			require.Equal(t, tmpDir, resp.AbsolutePathString)
			// Output is sorted
			require.Equal(t, []workspacesdk.LSFile{
				{
					Name:               "Downloads",
					AbsolutePathString: downloadsDir,
					IsDir:              true,
				},
				{
					Name:               "repos",
					AbsolutePathString: reposDir,
					IsDir:              true,
				},
				{
					Name:               "file.txt",
					AbsolutePathString: textFile,
					IsDir:              false,
				},
			}, resp.Contents)
		})
	}
}

func TestListFilesListDrives(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("skipping test on non-Windows OS")
	}

	fs := afero.NewOsFs()
	query := workspacesdk.LSRequest{
		Path:       []string{},
		Relativity: workspacesdk.LSRelativityRoot,
	}
	resp, err := listFiles(fs, nil, "", query)
	require.NoError(t, err)
	require.Contains(t, resp.Contents, workspacesdk.LSFile{
		Name:               "C:\\",
		AbsolutePathString: "C:\\",
		IsDir:              true,
	})

	query = workspacesdk.LSRequest{
		Path:       []string{"C:\\"},
		Relativity: workspacesdk.LSRelativityRoot,
	}
	resp, err = listFiles(fs, nil, "", query)
	require.NoError(t, err)

	query = workspacesdk.LSRequest{
		Path:       resp.AbsolutePath,
		Relativity: workspacesdk.LSRelativityRoot,
	}
	resp, err = listFiles(fs, nil, "", query)
	require.NoError(t, err)
	// System directory should always exist
	require.Contains(t, resp.Contents, workspacesdk.LSFile{
		Name:               "Windows",
		AbsolutePathString: "C:\\Windows",
		IsDir:              true,
	})

	query = workspacesdk.LSRequest{
		// Network drives are not supported.
		Path:       []string{"\\sshfs\\work"},
		Relativity: workspacesdk.LSRelativityRoot,
	}
	resp, err = listFiles(fs, nil, "", query)
	require.ErrorContains(t, err, "drive")
}

func TestListFilesHomeUsesEnvInfo(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	injectedHome := t.TempDir()
	subDir := filepath.Join(injectedHome, "project")
	require.NoError(t, fs.MkdirAll(subDir, 0o755))
	filePath := filepath.Join(subDir, "hello.txt")
	require.NoError(t, afero.WriteFile(fs, filePath, []byte("hi"), 0o600))

	resp, err := listFiles(fs, usershelltest.HomeEnvInfo(injectedHome), "", workspacesdk.LSRequest{
		Path:       []string{"project"},
		Relativity: workspacesdk.LSRelativityHome,
	})
	require.NoError(t, err)
	require.Equal(t, subDir, resp.AbsolutePathString)
	require.Equal(t, []workspacesdk.LSFile{
		{
			Name:               "hello.txt",
			AbsolutePathString: filePath,
			IsDir:              false,
		},
	}, resp.Contents)
}

func TestListFilesPathOnly(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	home := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		require.NoError(t, afero.WriteFile(fs, filepath.Join(home, name), []byte("x"), 0o600))
	}
	require.NoError(t, fs.MkdirAll(filepath.Join(home, "repos"), 0o755))
	envInfo := usershelltest.HomeEnvInfo(home)

	t.Run("SkipsReaddir", func(t *testing.T) {
		t.Parallel()

		var readdirCalls atomic.Int64
		countingFs := readdirCountingFs{Fs: fs, readdirCalls: &readdirCalls}
		resp, err := listFiles(countingFs, envInfo, "", workspacesdk.LSRequest{
			Path:       []string{},
			Relativity: workspacesdk.LSRelativityHome,
			PathOnly:   true,
		})
		require.NoError(t, err)
		require.Equal(t, home, resp.AbsolutePathString)
		require.Equal(t, pathToArray(home), resp.AbsolutePath)
		require.NotNil(t, resp.Contents)
		require.Empty(t, resp.Contents)
		require.Zero(t, readdirCalls.Load())
	})

	t.Run("WithoutPathOnlyListsContents", func(t *testing.T) {
		t.Parallel()

		var readdirCalls atomic.Int64
		countingFs := readdirCountingFs{Fs: fs, readdirCalls: &readdirCalls}
		resp, err := listFiles(countingFs, envInfo, "", workspacesdk.LSRequest{
			Path:       []string{},
			Relativity: workspacesdk.LSRelativityHome,
		})
		require.NoError(t, err)
		require.Equal(t, home, resp.AbsolutePathString)
		require.Len(t, resp.Contents, 4)
		require.Positive(t, readdirCalls.Load())
	})

	t.Run("NotADirectory", func(t *testing.T) {
		t.Parallel()

		_, err := listFiles(fs, envInfo, "", workspacesdk.LSRequest{
			Path:       []string{"a.txt"},
			Relativity: workspacesdk.LSRelativityHome,
			PathOnly:   true,
		})
		require.ErrorContains(t, err, "is not a directory")
	})

	t.Run("NonExistentDirectory", func(t *testing.T) {
		t.Parallel()

		_, err := listFiles(fs, envInfo, "", workspacesdk.LSRequest{
			Path:       []string{"missing"},
			Relativity: workspacesdk.LSRelativityHome,
			PathOnly:   true,
		})
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}
