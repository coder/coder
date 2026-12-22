package agentcontextconfig

import (
	"path/filepath"
	"strings"

	"github.com/coder/coder/v2/agent/usershell"
)

// ResolvePath resolves a single path that may be absolute,
// home-relative (~/ or ~), or relative to the given base
// directory. ~ expands against envInfo.HomeDir (defaulting to
// usershell.SystemEnvInfo when nil). Empty input returns empty.
func ResolvePath(envInfo usershell.EnvInfoer, raw, baseDir string) string {
	if envInfo == nil {
		envInfo = usershell.SystemEnvInfo{}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	switch {
	case raw == "~":
		home, err := envInfo.HomeDir()
		if err != nil || home == "" {
			return ""
		}
		return home
	case strings.HasPrefix(raw, "~/"):
		home, err := envInfo.HomeDir()
		if err != nil || home == "" {
			return ""
		}
		return filepath.Join(home, raw[2:])
	case filepath.IsAbs(raw):
		return raw
	default:
		if baseDir == "" {
			return ""
		}
		return filepath.Join(baseDir, raw)
	}
}

// ResolvePaths splits a comma-separated list of paths and
// resolves each entry independently. Empty entries and entries
// that resolve to empty strings are skipped.
func ResolvePaths(envInfo usershell.EnvInfoer, raw, baseDir string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if resolved := ResolvePath(envInfo, p, baseDir); resolved != "" {
			out = append(out, resolved)
		}
	}
	return out
}
