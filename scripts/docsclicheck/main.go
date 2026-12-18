// Command docsclicheck fails when the docs use a coder command, subcommand,
// or flag that the CLI doesn't have, so a PR that renames or removes one
// also has to fix the docs.
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/coder/coder/v2/enterprise/cli"
	"github.com/coder/flog"
)

// skipDirs are docs directories, relative to the docs directory, that the
// check skips: generated CLI reference, historical changelogs, and the style
// guide's examples.
var skipDirs = map[string]bool{
	"reference/cli": true,
	"changelogs":    true,
	".style":        true,
}

func main() {
	docsDir := flag.String("docs", "docs", "Path to the docs directory.")
	flag.Parse()

	root := &cli.RootCmd{}
	cmd, err := root.Command(root.EnterpriseSubcommands())
	if err != nil {
		flog.Fatalf("build the command tree: %v", err)
	}
	tree := newTree(cmd)

	var problems []problem
	err = filepath.WalkDir(*docsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(*docsDir, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[filepath.ToSlash(rel)] {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".md" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, p := range checkMarkdown(tree, string(b)) {
			p.file = path
			problems = append(problems, p)
		}
		return nil
	})
	if err != nil {
		flog.Fatalf("walk %s: %v", *docsDir, err)
	}

	for _, p := range problems {
		_, _ = fmt.Fprintf(os.Stderr, "%s:%d: %s: %s\n", p.file, p.line, p.msg, p.text)
	}
	if len(problems) > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "\n%d coder command(s) in the docs don't match the CLI. Fix the docs, or add %q to the line of an intentional mention, such as a removed command in an upgrade guide.\n", len(problems), ignoreMarker)
		os.Exit(1)
	}
	_, _ = fmt.Fprintln(os.Stdout, "docsclicheck: every coder command in the docs matches the CLI")
}
