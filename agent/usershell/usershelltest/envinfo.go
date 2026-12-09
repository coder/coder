package usershelltest

import (
	"os/user"
	"runtime"
	"slices"
	"strings"

	"github.com/coder/coder/v2/agent/usershell"
)

// EnvInfo is a usershell.EnvInfoer backed by usershell.SystemEnvInfo with
// optional per-field overrides for tests.
type EnvInfo struct {
	usershell.SystemEnvInfo
	// Home overrides HomeDir(), User().HomeDir, and HOME (plus USERPROFILE on
	// Windows) in Environ() when non-empty.
	Home string
	// HomeErr causes HomeDir() to return ("", HomeErr) when non-nil.
	HomeErr error
	// Env replaces Environ() verbatim when non-nil (an empty non-nil slice
	// yields an empty environment; Home and ExtraEnv are not applied to Environ()).
	Env []string
	// ExtraEnv is appended to SystemEnvInfo.Environ() when Env is nil.
	ExtraEnv []string
	// ShellPath overrides Shell() when non-empty.
	ShellPath string
	// ModifyCmd overrides ModifyCommand() when non-nil.
	ModifyCmd func(name string, args ...string) (string, []string)
}

var _ usershell.EnvInfoer = (*EnvInfo)(nil)

// HomeEnvInfo returns an EnvInfo whose home directory, user home directory,
// and home environment variables point to dir.
func HomeEnvInfo(dir string) *EnvInfo {
	return &EnvInfo{Home: dir}
}

func (e *EnvInfo) HomeDir() (string, error) {
	if e.HomeErr != nil {
		return "", e.HomeErr
	}
	if e.Home != "" {
		return e.Home, nil
	}
	return e.SystemEnvInfo.HomeDir()
}

func (e *EnvInfo) User() (*user.User, error) {
	u, err := e.SystemEnvInfo.User()
	if err != nil {
		return nil, err
	}
	if e.Home == "" || u == nil {
		return u, nil
	}
	copied := *u
	copied.HomeDir = e.Home
	return &copied, nil
}

func (e *EnvInfo) Shell(username string) (string, error) {
	if e.ShellPath != "" {
		return e.ShellPath, nil
	}
	return e.SystemEnvInfo.Shell(username)
}

func (e *EnvInfo) ModifyCommand(name string, args ...string) (string, []string) {
	if e.ModifyCmd != nil {
		return e.ModifyCmd(name, args...)
	}
	return e.SystemEnvInfo.ModifyCommand(name, args...)
}

func (e *EnvInfo) Environ() []string {
	if e.Env != nil {
		return slices.Clone(e.Env)
	}
	base := e.SystemEnvInfo.Environ()
	if e.Home == "" {
		if len(e.ExtraEnv) == 0 {
			return base
		}
		out := make([]string, 0, len(base)+len(e.ExtraEnv))
		out = append(out, base...)
		out = append(out, e.ExtraEnv...)
		return out
	}

	out := make([]string, 0, len(base)+len(e.ExtraEnv)+4)
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok && isHomeEnvKey(k) {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "HOME="+e.Home)
	switch runtime.GOOS {
	case "windows":
		out = append(out, "USERPROFILE="+e.Home)
	case "darwin":
		// An empty temp HOME lacks ~/.bash_profile; silence macOS bash's zsh
		// deprecation banner and disable ~/.bash_sessions exit hooks.
		out = append(out, "BASH_SILENCE_DEPRECATION_WARNING=1", "SHELL_SESSIONS_DISABLE=1")
	}
	out = append(out, e.ExtraEnv...)
	return out
}

func isHomeEnvKey(key string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(key, "HOME") || strings.EqualFold(key, "USERPROFILE")
	}
	return key == "HOME"
}
