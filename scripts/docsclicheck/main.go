// Command docsclicheck fails when the docs use a coder command, subcommand,
// or flag that the CLI doesn't have, a deprecated one, or an alias in place
// of the name that the docs use. A PR that renames, deprecates, or removes
// one then has to fix the docs too.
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
	tree := newTree(cmd, defaultOverrides)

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
		text := p.text
		if len(text) > 120 {
			text = text[:117] + "..."
		}
		_, _ = fmt.Fprintf(os.Stderr, "%s:%d: %s: %s\n", p.file, p.line, p.msg, text)
	}
	if len(problems) > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "\n%d problem(s) with coder commands in the docs. Fix the docs, or add %q to the line of an intentional mention, such as a removed or deprecated command in an upgrade guide.\n", len(problems), ignoreMarker)
		os.Exit(1)
	}
	_, _ = fmt.Fprintln(os.Stdout, "docsclicheck: every coder command in the docs matches the CLI and uses its current name")
}
