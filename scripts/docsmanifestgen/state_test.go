package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/scripts/docgenenv"
)

func writeDocs(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	return dir
}

// statePage returns a Markdown page whose front matter sets states.
func statePage(title string, states ...string) string {
	fm := "---\ntitle: " + title + "\n"
	if len(states) > 0 {
		fm += "state: [" + strings.Join(states, ", ") + "]\n"
	}
	return fm + "---\n\n# " + title + "\n"
}

func TestRepeatedStates(t *testing.T) {
	t.Parallel()

	const (
		root    = "versions: [main]\nroutes:\n  - folder: home\n"
		home    = "title: Home\npath: ./index.md\nchildren:\n  - title: A\n    path: ./a.md\n"
		homeSub = "title: Home\npath: ./index.md\nchildren:\n  - folder: sub\n"
		sub     = "title: Sub\npath: ./index.md\nchildren:\n  - folder: x\n"
		x       = "title: X\npath: ./index.md\n"
	)
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string // Error substrings, one per expected error.
	}{
		{
			name: "NoStates",
			files: map[string]string{
				"home/sidebar.yml": home,
				"home/index.md":    statePage("Home"),
				"home/a.md":        statePage("A"),
			},
		},
		{
			name: "DifferentStateOnDescendant",
			files: map[string]string{
				"home/sidebar.yml": home,
				"home/index.md":    statePage("Home", "premium"),
				"home/a.md":        statePage("A", "early access"),
			},
		},
		{
			name: "SameStateOnSiblings",
			files: map[string]string{
				"home/sidebar.yml": "title: Home\npath: ./index.md\nchildren:\n  - title: A\n    path: ./a.md\n  - title: B\n    path: ./b.md\n",
				"home/index.md":    statePage("Home"),
				"home/a.md":        statePage("A", "beta"),
				"home/b.md":        statePage("B", "beta"),
			},
		},
		{
			name: "ChildRepeatsParent",
			files: map[string]string{
				"home/sidebar.yml": home,
				"home/index.md":    statePage("Home", "premium"),
				"home/a.md":        statePage("A", "premium"),
			},
			want: []string{`./home/a.md: Home > A: state "premium" is already set on ancestor "Home" in ./home/index.md`},
		},
		{
			name: "OnlyRepeatedValueReported",
			files: map[string]string{
				"home/sidebar.yml": home,
				"home/index.md":    statePage("Home", "premium"),
				"home/a.md":        statePage("A", "premium", "beta"),
			},
			want: []string{`./home/a.md: Home > A: state "premium"`},
		},
		{
			name: "StateListedTwiceOnOneRoute",
			files: map[string]string{
				"home/sidebar.yml": "title: Home\npath: ./index.md\n",
				"home/index.md":    statePage("Home", "beta", "beta"),
			},
			want: []string{`./home/index.md: Home: state "beta" is listed more than once`},
		},
		{
			name: "FolderFileRepeatsAncestor",
			files: map[string]string{
				"home/sidebar.yml":       homeSub,
				"home/sub/sidebar.yml":   sub,
				"home/sub/x/sidebar.yml": x,
				"home/index.md":          statePage("Home", "premium"),
				"home/sub/index.md":      statePage("Sub"),
				"home/sub/x/index.md":    statePage("X", "premium"),
			},
			want: []string{`./home/sub/x/index.md: Home > Sub > X: state "premium" is already set on ancestor "Home" in ./home/index.md`},
		},
		{
			name: "EachRepeatReportedAgainstFirstAncestor",
			files: map[string]string{
				"home/sidebar.yml":       homeSub,
				"home/sub/sidebar.yml":   sub,
				"home/sub/x/sidebar.yml": x,
				"home/index.md":          statePage("Home", "beta"),
				"home/sub/index.md":      statePage("Sub", "beta"),
				"home/sub/x/index.md":    statePage("X", "beta"),
			},
			want: []string{
				`./home/sub/index.md: Home > Sub: state "beta" is already set on ancestor "Home" in ./home/index.md`,
				`./home/sub/x/index.md: Home > Sub > X: state "beta" is already set on ancestor "Home" in ./home/index.md`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"sidebar.yml": root}
			for name, body := range tc.files {
				files[name] = body
			}
			dir := writeDocs(t, files)
			m, err := docgenenv.BuildManifest(dir)
			require.NoError(t, err)

			errs := repeatedStates(m)
			require.Len(t, errs, len(tc.want), "errors: %v", errs)
			for i, want := range tc.want {
				require.ErrorContains(t, errs[i], want)
			}
		})
	}
}

func TestCheckReportsRepeatedStates(t *testing.T) {
	t.Parallel()

	dir := writeDocs(t, map[string]string{
		"sidebar.yml":      "versions: [main]\nroutes:\n  - folder: home\n",
		"home/index.md":    statePage("Home", "premium"),
		"home/a.md":        statePage("A", "premium"),
		"home/sidebar.yml": "title: Home\npath: ./index.md\nchildren:\n  - title: A\n    path: ./a.md\n",
	})

	err := run([]string{"check", "-docs", dir})
	require.ErrorContains(t, err, `./home/a.md: Home > A: state "premium" is already set on ancestor "Home" in ./home/index.md`)
}

func TestCheckReportsUnlistedPages(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string // Empty when the check passes.
	}{
		{
			name: "AllListed",
			files: map[string]string{
				"home/sidebar.yml": "title: Home\npath: ./index.md\nchildren:\n  - title: A\n    path: ./a.md\n",
			},
		},
		{
			name: "PageMissingFromSidebar",
			files: map[string]string{
				"home/sidebar.yml": "title: Home\npath: ./index.md\n",
			},
			want: "home/a.md: not listed in home/sidebar.yml",
		},
		{
			name: "FolderWithoutSidebar",
			files: map[string]string{
				"home/sidebar.yml": "title: Home\npath: ./index.md\nchildren:\n  - title: A\n    path: ./a.md\n",
				"home/extra/b.md":  "# page\n",
			},
			want: "home/extra/b.md: not listed in home/extra/sidebar.yml",
		},
		{
			name: "ParentPageBesideItsFolder",
			files: map[string]string{
				"home/sidebar.yml":     "title: Home\npath: ./index.md\nchildren:\n  - title: A\n    path: ./a.md\n  - folder: sub\n",
				"home/sub.md":          "# page\n",
				"home/sub/sidebar.yml": "title: Sub\npath: ../sub.md\n",
			},
		},
		{
			name: "ListedByAnotherFolder",
			files: map[string]string{
				"home/sidebar.yml": "title: Home\npath: ./index.md\nchildren:\n  - title: A\n    path: ./a.md\n  - title: Far\n    path: ../far/x.md\n",
				"far/x.md":         "# page\n",
			},
			want: "far/x.md: listed in home/sidebar.yml, not in the sidebar of its own folder",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"sidebar.yml":   "versions: [main]\nroutes:\n  - folder: home\n",
				"home/index.md": "# page\n",
				"home/a.md":     "# page\n",
			}
			for name, body := range tc.files {
				files[name] = body
			}
			dir := writeDocs(t, files)
			require.NoError(t, run([]string{"build", "-docs", dir}))

			err := run([]string{"check", "-docs", dir})
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
		})
	}
}
