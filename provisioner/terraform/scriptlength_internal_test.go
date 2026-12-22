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
		displayName  string
		errContains  string
	}{
		// x86 always uses 4 KiB pages, so the single-argument cap is 32 * 4 KiB.
		{name: "LinuxAmd64AtLimit", os: "linux", arch: "amd64", script: strings.Repeat("a", 131_071)},
		{name: "LinuxAmd64OverLimit", os: "linux", arch: "amd64", script: strings.Repeat("a", 131_072), errContains: `script "coder_script.script1" for agent "dev1" is 131072 bytes and cannot fit within the 131071-byte argument limit on linux/amd64`},
		// arm64 kernels may use 64 KiB pages, so the cap may be 32 * 64 KiB.
		{name: "LinuxArm64AtLimit", os: "linux", arch: "arm64", script: strings.Repeat("a", 2_097_151)},
		{name: "LinuxArm64OverLimit", os: "linux", arch: "arm64", script: strings.Repeat("a", 2_097_152), errContains: "cannot fit within the 2097151-byte argument limit"},
		{name: "DevcontainerUsesLinuxLimit", os: "darwin", arch: "amd64", devcontainer: true, script: strings.Repeat("a", 131_072), errContains: `script "coder_script.script1" for agent "container" is 131072 bytes`},
		{name: "DevcontainerUsesAgentArchitecture", os: "darwin", arch: "arm64", devcontainer: true, script: strings.Repeat("a", 131_072)},
		{name: "WindowsAtByteLimit", os: "windows", script: strings.Repeat("a", 32_511)},
		{name: "WindowsOverByteLimit", os: "windows", script: strings.Repeat("a", 32_512), errContains: "is 32512 bytes and cannot fit within the 32511-byte argument limit on windows"},
		{name: "WindowsMultibyteOverByteLimit", os: "windows", script: strings.Repeat("é", 20_000), errContains: "is 40000 bytes and cannot fit within the 32511-byte argument limit on windows"},
		{name: "WindowsEscaping", os: "windows", script: strings.Repeat(`\" `, 6000)},
		{name: "UnknownArchitecture", os: "linux", script: strings.Repeat("a", 131_072)},
		{name: "DarwinAboveLinuxLimit", os: "darwin", script: strings.Repeat("a", 131_072)},
		{name: "DarwinOverLimit", os: "darwin", displayName: "Startup", script: strings.Repeat("a", 1<<20), errContains: `script "Startup" for agent "dev1" is 1048576 bytes and cannot fit within the 1048575-byte argument limit on darwin`},
		{name: "UnknownOSNotChecked", os: "plan9", script: strings.Repeat("a", 1<<21)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			scripts := []*proto.Script{{ResourceAddress: "coder_script.script1", Script: c.script}}
			if c.displayName != "" {
				scripts[0].ResourceAddress = ""
				scripts[0].DisplayName = c.displayName
			}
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
				if c.arch == "" {
					require.True(t, strings.HasSuffix(err.Error(), " on "+c.os), err.Error())
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}
