package main

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"
)

const (
	maxIncludeDepth = 16
	hookSettings    = ".claude/settings.json"
)

var (
	includePattern = regexp.MustCompile(`^[[:space:]]*(-[[:space:]]+)?@([^[:space:]` + "`" + `)>]+)`)
	localPath      = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)
)

func referenced(t *tree, notices report) map[string]bool {
	type include struct {
		name  string
		depth int
	}
	var queue []include
	seen := make(map[string]bool)
	references := make(map[string]bool)
	for name := range t.entries {
		if instruction(name) {
			queue = append(queue, include{name: name})
			seen[name] = true
		}
	}
	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]
		f, err := t.read(item.name)
		if err != nil {
			notices.add("%q include inspection skipped: %s", item.name, err)
			continue
		}
		if f.mode == symlinkMode {
			continue
		}
		for i, line := range strings.Split(f.text, "\n") {
			match := includePattern.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			ref := strings.TrimRight(match[2], ",:;)")
			// Ignore bare mentions but follow sibling files such as @guide.md.
			if !strings.Contains(ref, "/") && path.Ext(ref) == "" {
				continue
			}
			name := path.Join(path.Dir(item.name), ref)
			if path.IsAbs(ref) || strings.ContainsAny(ref, ":\\") || name == ".." || strings.HasPrefix(name, "../") {
				notices.add("%q:%d unsupported include reference", item.name, i+1)
				continue
			}
			references[name] = true
			if !seen[name] && item.depth == maxIncludeDepth {
				notices.add("%q:%d deeper includes skipped (limit %d)", item.name, i+1, maxIncludeDepth)
				continue
			}
			if !seen[name] {
				queue = append(queue, include{name: name, depth: item.depth + 1})
				seen[name] = true
			}
		}
	}
	for _, name := range hookReferences(t, notices) {
		references[name] = true
	}
	return references
}

func hookReferences(t *tree, notices report) []string {
	f, err := t.read(hookSettings)
	if err != nil {
		notices.add("%q hook inspection skipped: %s", hookSettings, err)
		return nil
	}
	if f.mode == symlinkMode {
		notices.add("%q hook inspection skipped: settings is a symbolic link", hookSettings)
		return nil
	}
	if f.mode == "" {
		return nil
	}
	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string
				Command string
			}
		}
	}
	if err := json.Unmarshal([]byte(f.text), &settings); err != nil {
		notices.add("%q hook inspection skipped: invalid hook settings", hookSettings)
		return nil
	}
	var paths []string
	for _, groups := range settings.Hooks {
		for _, group := range groups {
			for _, hook := range group.Hooks {
				if hook.Type != "command" {
					continue
				}
				command := strings.TrimSpace(hook.Command)
				name := path.Clean(command)
				// Only literal repository-relative paths can be resolved safely.
				if !strings.Contains(command, "/") || !localPath.MatchString(command) ||
					path.IsAbs(command) || name == "." || name == ".." || strings.HasPrefix(name, "../") {
					notices.add("%q unsupported hook command reference", hookSettings)
					continue
				}
				paths = append(paths, name)
			}
		}
	}
	return paths
}
