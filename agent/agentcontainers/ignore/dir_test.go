package ignore_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/agent/agentcontainers/ignore"
	"github.com/coder/coder/v2/agent/usershell"
)

type fakeIgnoreEnvInfo struct {
	usershell.SystemEnvInfo
	home string
}

func (e fakeIgnoreEnvInfo) HomeDir() (string, error) {
	return e.home, nil
}

func TestFilePathToParts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path     string
		expected []string
	}{
		{"", []string{}},
		{"/", []string{}},
		{"foo", []string{"foo"}},
		{"/foo", []string{"foo"}},
		{"./foo/bar", []string{"foo", "bar"}},
		{"../foo/bar", []string{"..", "foo", "bar"}},
		{"foo/bar/baz", []string{"foo", "bar", "baz"}},
		{"/foo/bar/baz", []string{"foo", "bar", "baz"}},
		{"foo/../bar", []string{"bar"}},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("`%s`", tt.path), func(t *testing.T) {
			t.Parallel()

			parts := ignore.FilePathToParts(tt.path)
			require.Equal(t, tt.expected, parts)
		})
	}
}

func TestLoadGlobalPatternsUsesEnvInfo(t *testing.T) {
	t.Parallel()

	fs := afero.NewMemMapFs()
	injectedHome := t.TempDir()
	excludesPath := filepath.Join(injectedHome, ".gitignore_global")

	require.NoError(t, afero.WriteFile(fs, excludesPath, []byte("ignored_dir/\n"), 0o600))
	require.NoError(t, afero.WriteFile(fs, filepath.Join(injectedHome, ".gitconfig"), []byte(fmt.Sprintf("[core]\n\texcludesFile = %q\n", filepath.ToSlash(excludesPath))), 0o600))

	patterns, err := ignore.LoadGlobalPatterns(fs, fakeIgnoreEnvInfo{home: injectedHome})
	require.NoError(t, err)
	require.NotEmpty(t, patterns)

	matcher := gitignore.NewMatcher(patterns)
	require.True(t, matcher.Match([]string{"project", "ignored_dir"}, true))
	require.False(t, matcher.Match([]string{"project", "kept_dir"}, true))
}
