package terraform

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/provisionersdk/proto"
)

func TestScriptLengthValidation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		os           string
		arch         string
		script       string
		devcontainer bool
		errContains  string
	}{
		// x86 always uses 4 KiB pages, so the single-argument cap is 32 * 4 KiB.
		{name: "LinuxAmd64AtLimit", os: "linux", arch: "amd64", script: strings.Repeat("a", 131_071)},
		{name: "LinuxAmd64OverLimit", os: "linux", arch: "amd64", script: strings.Repeat("a", 131_072), errContains: `script "coder_script.script1" for agent "dev1" is 131072 bytes, which exceeds the 131071 bytes the agent can run on linux/amd64`},
		// arm64 kernels may use 64 KiB pages, so the cap may be 32 * 64 KiB.
		{name: "LinuxArm64AtLimit", os: "linux", arch: "arm64", script: strings.Repeat("a", 2_097_151)},
		{name: "LinuxArm64OverLimit", os: "linux", arch: "arm64", script: strings.Repeat("a", 2_097_152), errContains: "exceeds the 2097151 bytes"},
		{name: "DevcontainerUsesLinuxLimit", os: "darwin", arch: "amd64", devcontainer: true, script: strings.Repeat("a", 131_072), errContains: `script "coder_script.script1" for agent "container" is 131072 bytes`},
		{name: "DevcontainerUsesAgentArchitecture", os: "darwin", arch: "arm64", devcontainer: true, script: strings.Repeat("a", 131_072)},
		// Windows limits UTF-16 characters, so a two-byte character counts once.
		{name: "WindowsAtLimit", os: "windows", script: strings.Repeat("é", 32_766)},
		{name: "WindowsOverLimit", os: "windows", script: strings.Repeat("a", 32_767), errContains: "exceeds the 32766 characters"},
		{name: "DarwinAboveLinuxLimit", os: "darwin", script: strings.Repeat("a", 131_072)},
		{name: "DarwinOverLimit", os: "darwin", script: strings.Repeat("a", 1<<20), errContains: "exceeds the 1048575 bytes"},
		{name: "UnknownOSNotChecked", os: "plan9", script: strings.Repeat("a", 1<<21)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			scripts := []*proto.Script{{ResourceAddress: "coder_script.script1", Script: c.script}}
			agent := &proto.Agent{Name: "dev1", OperatingSystem: c.os, Architecture: c.arch}
			if c.devcontainer {
				agent.Devcontainers = []*proto.Devcontainer{{Name: "container", Scripts: scripts}}
			} else {
				agent.Scripts = scripts
			}
			resources := []*proto.Resource{{Agents: []*proto.Agent{agent}}}
			require.NoError(t, validateScriptLengths(proto.GraphSource_SOURCE_STATE, resources))
			err := validateScriptLengths(proto.GraphSource_SOURCE_PLAN, resources)
			if c.errContains != "" {
				require.ErrorContains(t, err, c.errContains)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
