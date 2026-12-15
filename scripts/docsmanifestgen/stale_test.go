package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckReportsStaleManifest(t *testing.T) {
	t.Parallel()

	page := func(description string) string {
		return "---\ndescription: " + description + "\n---\n\n# Home\n"
	}
	dir := writeDocs(t, map[string]string{
		"sidebar.yml":      "versions: [main]\nroutes:\n  - folder: home\n",
		"home/sidebar.yml": "title: Home\npath: ./index.md\n",
		"home/index.md":    page("Start here."),
	})
	check := func() error { return run([]string{"check", "-docs", dir}) }
	const stale = "manifest.json: out of date; run make gen/docs-manifest"

	require.ErrorContains(t, check(), stale, "no manifest.json")

	// One line, unlike the formatted file that make gen writes.
	manifest := `{"versions":["main"],"routes":[{"title":"Home","description":"Start here.","path":"./home/index.md"}]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o600))
	require.NoError(t, check())

	require.NoError(t, os.WriteFile(filepath.Join(dir, "home", "index.md"), []byte(page("Begin here.")), 0o600))
	require.ErrorContains(t, check(), stale, "front matter edited")
}
