package main

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/coder/coder/v2/codersdk/x/agenthooks"
)

type instructionFinding string

const (
	protectedPath instructionFinding = "protected_path"
	ambiguousPath instructionFinding = "ambiguous_path"
)

type fileTarget struct {
	Path string `json:"path"`
}

func reviewInstructionWrite(data agenthooks.PreToolUseData) instructionFinding {
	switch data.ToolName {
	case "write_file":
		var target fileTarget
		if err := json.Unmarshal(data.ToolInput, &target); err != nil {
			return ambiguousPath
		}
		return reviewPath(target.Path)
	case "edit_files":
		var batch struct {
			Files []fileTarget `json:"files"`
		}
		if err := json.Unmarshal(data.ToolInput, &batch); err != nil || len(batch.Files) == 0 {
			return ambiguousPath
		}
		for _, target := range batch.Files {
			if finding := reviewPath(target.Path); finding != "" {
				return finding
			}
		}
	}
	return ""
}

func reviewPath(raw string) instructionFinding {
	name := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	drive := len(name) >= 3 && name[1:3] == ":/" &&
		(name[0] >= 'A' && name[0] <= 'Z' || name[0] >= 'a' && name[0] <= 'z')
	unc := strings.HasPrefix(name, "//")
	// Relative paths depend on an unknown working directory, and a single
	// leading Windows separator depends on the current drive.
	if !drive && !unc && (!strings.HasPrefix(name, "/") || strings.HasPrefix(strings.TrimSpace(raw), "\\")) {
		return ambiguousPath
	}
	if drive {
		name = name[2:]
	}
	parts := strings.Split(strings.TrimLeft(name, "/"), "/")
	if unc && (strings.HasPrefix(name, "///") || len(parts) < 3 || parts[0] == "" || parts[1] == "") {
		return ambiguousPath
	}
	for i, part := range parts {
		if part == "" || part == "." || part == ".." || strings.IndexFunc(part, unicode.IsControl) >= 0 {
			return ambiguousPath
		}
		if (drive || unc) && (strings.TrimRight(part, ". ") != part || strings.ContainsAny(part, `<>:"|?*`)) {
			return ambiguousPath
		}
		parts[i] = strings.ToLower(part)
	}

	switch parts[len(parts)-1] {
	case "agents.md", "claude.md", ".cursorrules", "skill.md":
		return protectedPath
	}
	for i := 1; i < len(parts); i++ {
		switch parts[i-1] + "/" + parts[i] {
		case ".claude/scripts", ".github/hooks", "scripts/githooks":
			return protectedPath
		case ".claude/settings.json":
			if i == len(parts)-1 {
				return protectedPath
			}
		}
	}
	return ""
}
