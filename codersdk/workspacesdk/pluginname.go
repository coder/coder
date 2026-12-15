package workspacesdk

import (
	"golang.org/x/xerrors"
)

// MaxPluginNameLength is the maximum length in bytes of an Agent Plugin name.
const MaxPluginNameLength = 64

// ValidatePluginName checks name against the Agent Plugins manifest name
// grammar: 1 to MaxPluginNameLength bytes from [a-z0-9.-], starting and
// ending with an alphanumeric character, with no "--" or ".." runs.
func ValidatePluginName(name string) error {
	if name == "" {
		return xerrors.New("plugin name is required")
	}
	if len(name) > MaxPluginNameLength {
		return xerrors.Errorf("plugin name is %d bytes, maximum is %d", len(name), MaxPluginNameLength)
	}
	for i, c := range name {
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if isAlnum {
			continue
		}
		if c != '.' && c != '-' {
			return xerrors.Errorf("plugin name %q contains invalid character %q; allowed are a-z, 0-9, '.', and '-'", name, c)
		}
		if i == 0 || i == len(name)-1 {
			return xerrors.Errorf("plugin name %q must start and end with a letter or digit", name)
		}
		if rune(name[i-1]) == c {
			return xerrors.Errorf("plugin name %q must not contain %q", name, string([]rune{c, c}))
		}
	}
	return nil
}
