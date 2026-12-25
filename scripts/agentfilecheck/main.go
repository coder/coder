// Command agentfilecheck prints advisory review notices for agent files.
package main

import (
	"flag"
	"fmt"
	"os"
	"path"
	"slices"
	"sort"
	"strings"
)

const maxFileSize = 256 << 10

func main() {
	base := flag.String("base", os.Getenv("AGENTFILECHECK_BASE"), "compare this Git revision to HEAD (default: review staged and working-tree changes against HEAD)")
	flag.Parse()
	head := ""
	if *base == "" {
		*base = "HEAD"
	} else {
		head = "HEAD"
	}
	if err := compare(*base, head); err != nil {
		fmt.Printf("warning: agent file review skipped: %v\n", err)
	}
}

type report map[string]struct{}

func (r report) add(format string, args ...any) {
	r[fmt.Sprintf(format, args...)] = struct{}{}
}

func compare(base, head string) error {
	repo, err := git(".", "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("Git repository unavailable")
	}
	dir := strings.TrimSuffix(string(repo), "\n")
	rev, err := git(dir, "rev-parse", "--verify", "--end-of-options", base+"^{tree}")
	if err != nil {
		return fmt.Errorf("base %q unavailable", base)
	}
	base = strings.TrimSpace(string(rev))
	old, err := gitTree(dir, base)
	if err != nil {
		return err
	}

	var targets []*tree
	if head != "" {
		newTree, err := gitTree(dir, head)
		if err != nil {
			return err
		}
		targets = append(targets, newTree)
	} else {
		index, working, err := localTrees(dir)
		if err != nil {
			return err
		}
		defer working.root.Close()
		targets = append(targets, index, working)
	}

	notices := make(report)
	oldPaths := referenced(old, notices)
	for _, target := range targets {
		paths := referenced(target, notices)
		changes, err := changedPaths(dir, base, target)
		if err != nil {
			return err
		}
		for _, name := range changes {
			if sensitive(name) || oldPaths[name] || paths[name] {
				reviewChange(notices, old, target, name)
			}
		}
	}
	lines := make([]string, 0, len(notices))
	for line := range notices {
		lines = append(lines, line)
	}
	sort.Strings(lines)
	for _, line := range lines {
		fmt.Println("warning: agent file review:", line)
	}
	return nil
}

func instruction(name string) bool {
	switch path.Base(name) {
	case "AGENTS.md", "AGENTS.local.md", "CLAUDE.md", ".cursorrules":
		return true
	}
	return false
}

func sensitive(name string) bool {
	if instruction(name) {
		return true
	}
	switch name {
	case hookSettings, "scripts/check_agents_structure.sh", ".agents/docs":
		return true
	}
	for _, prefix := range []string{
		"skills/", ".agents/skills/", ".claude/skills/", ".codex/skills/", ".claude/docs/",
		".claude/scripts/", ".github/hooks/", "scripts/githooks/", "scripts/agentfilecheck/",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func reviewChange(notices report, old, target *tree, name string) {
	before, oldErr := old.read(name)
	after, newErr := target.read(name)
	switch {
	case oldErr != nil || newErr != nil:
		notices.add("%q changed (content inspection skipped: %s)", name, skippedReason(oldErr, newErr))
	case before.mode == "":
		notices.add("%q added", name)
	case after.mode == "":
		notices.add("%q removed", name)
	case before.mode != after.mode:
		notices.add("%q mode changed %s -> %s", name, before.mode, after.mode)
	default:
		notices.add("%q changed", name)
	}
	if oldErr != nil || newErr != nil {
		return
	}
	if before.mode == symlinkMode {
		notices.add("%q previous link target %q", name, before.text)
		before.text = ""
	}
	if after.mode == symlinkMode {
		notices.add("%q new link target %q", name, after.text)
		return
	}
	reviewControls(notices, name, before.text, after.text)
}

func skippedReason(previous, next error) string {
	if previous != nil {
		return previous.Error()
	}
	return next.Error()
}

func reviewControls(notices report, name, before, after string) {
	// Match unchanged lines even when other lines were added or removed.
	oldLines := make(map[string]int)
	for line := range strings.SplitSeq(before, "\n") {
		oldLines[line]++
	}
	for i, line := range strings.Split(after, "\n") {
		if oldLines[line] > 0 {
			oldLines[line]--
			continue
		}
		var points []rune
		for _, r := range line {
			if concealed(r) && !slices.Contains(points, r) {
				points = append(points, r)
			}
		}
		if len(points) > 0 {
			codes := make([]string, 0, len(points))
			for _, r := range points {
				codes = append(codes, fmt.Sprintf("%U", r))
			}
			notices.add("%q:%d contains control characters %s", name, i+1, strings.Join(codes, ", "))
		}
	}
}

func concealed(r rune) bool {
	return r == 0x061c || r == 0x200b || r == 0x200e || r == 0x200f ||
		r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 ||
		r >= 0xe0000 && r <= 0xe007f
}
