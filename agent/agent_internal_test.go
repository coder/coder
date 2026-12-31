package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/agent/agentcontext"
	"github.com/coder/coder/v2/agent/agentcontextconfig"
	"github.com/coder/coder/v2/agent/agentscripts"
	"github.com/coder/coder/v2/agent/usershell/usershelltest"
	"github.com/coder/coder/v2/codersdk"
	agentsdk "github.com/coder/coder/v2/codersdk/agentsdk"
)

// platformAbsPath constructs an absolute path that is valid
// on the current platform. On Windows, paths must include a
// drive letter to be considered absolute.
func platformAbsPath(parts ...string) string {
	if runtime.GOOS == "windows" {
		return `C:\` + filepath.Join(parts...)
	}
	return "/" + filepath.Join(parts...)
}

func TestContextConfigAPI_InitOnce(t *testing.T) {
	t.Parallel()

	// After the fix, contextConfigAPI is set once in init() and
	// never reassigned. Resolve() evaluates lazily via the
	// manifest, so there is no concurrent write to race with.
	dir1 := platformAbsPath("dir1")
	dir2 := platformAbsPath("dir2")

	a := &agent{}
	a.manifest.Store(&agentsdk.Manifest{Directory: dir1})
	a.contextConfigAPI = agentcontextconfig.NewAPI(func() string {
		if m := a.manifest.Load(); m != nil {
			return m.Directory
		}
		return ""
	}, agentcontextconfig.Config{})

	mcpFiles1 := a.contextConfigAPI.MCPConfigFiles()
	require.NotEmpty(t, mcpFiles1)
	require.Contains(t, mcpFiles1[0], dir1)

	// Simulate manifest update on reconnection -- no field
	// reassignment needed, the lazy closure picks it up.
	a.manifest.Store(&agentsdk.Manifest{Directory: dir2})
	mcpFiles2 := a.contextConfigAPI.MCPConfigFiles()
	require.NotEmpty(t, mcpFiles2)
	require.Contains(t, mcpFiles2[0], dir2)
}

func TestClassifyCoordinatorRPCExit(t *testing.T) {
	t.Parallel()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name      string
		ctx       context.Context
		retErr    error
		reason    codersdk.DisconnectReason
		initiator codersdk.DisconnectInitiator
	}{
		{
			name:      "local shutdown, no error",
			ctx:       canceled,
			retErr:    nil,
			reason:    codersdk.DisconnectReasonServerShutdown,
			initiator: codersdk.DisconnectInitiatorAgent,
		},
		{
			name:      "local shutdown, with cleanup error",
			ctx:       canceled,
			retErr:    xerrors.New("close timed out"),
			reason:    codersdk.DisconnectReasonServerShutdown,
			initiator: codersdk.DisconnectInitiatorAgent,
		},
		{
			name:      "remote graceful, no error",
			ctx:       context.Background(),
			retErr:    nil,
			reason:    codersdk.DisconnectReasonGraceful,
			initiator: codersdk.DisconnectInitiatorServer,
		},
		{
			name:      "stream broke unexpectedly",
			ctx:       context.Background(),
			retErr:    xerrors.New("read: connection reset"),
			reason:    codersdk.DisconnectReasonNetworkError,
			initiator: codersdk.DisconnectInitiatorNetwork,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reason, initiator := classifyCoordinatorRPCExit(tc.ctx, tc.retErr)
			require.Equal(t, tc.reason, reason)
			require.Equal(t, tc.initiator, initiator)
		})
	}
}

func TestExpandPathToAbs_UsesEnvInfo(t *testing.T) {
	t.Parallel()

	home := platformAbsPath("injected", "home")
	proj := platformAbsPath("injected", "proj")
	a := &agent{
		envInfo: &usershelltest.EnvInfo{
			Home: home,
			Env: []string{
				"HOME=" + home,
				"PROJECT_DIR=" + proj,
				"DUP=first",
				"DUP=second",
			},
		},
	}

	t.Run("Empty", func(t *testing.T) {
		t.Parallel()
		got, err := a.expandPathToAbs("")
		require.NoError(t, err)
		require.Equal(t, "", got)
	})

	t.Run("Tilde", func(t *testing.T) {
		t.Parallel()
		got, err := a.expandPathToAbs("~/repo")
		require.NoError(t, err)
		require.Equal(t, filepath.Join(home, "repo"), got)
	})

	t.Run("Relative", func(t *testing.T) {
		t.Parallel()
		got, err := a.expandPathToAbs("sub/dir")
		require.NoError(t, err)
		require.Equal(t, filepath.Join(home, "sub", "dir"), got)
	})

	t.Run("EnvVars", func(t *testing.T) {
		t.Parallel()
		got, err := a.expandPathToAbs(filepath.Join("$HOME", "code"))
		require.NoError(t, err)
		require.Equal(t, filepath.Join(home, "code"), got)

		got, err = a.expandPathToAbs(filepath.Join("${PROJECT_DIR}", "$DUP"))
		require.NoError(t, err)
		require.Equal(t, filepath.Join(proj, "second"), got)
	})

	t.Run("EmptyExpansionResolvesToHomeDir", func(t *testing.T) {
		t.Parallel()
		noHomeEnv := &agent{
			envInfo: &usershelltest.EnvInfo{
				Home: home,
				Env:  []string{},
			},
		}
		got, err := noHomeEnv.expandPathToAbs("$HOME")
		require.NoError(t, err)
		require.Equal(t, home, got)

		// When $UNSET expands to empty before a separator, the remaining path
		// is rooted on Unix ("/code") and relative on Windows ("\code" -> joined with home).
		got, err = noHomeEnv.expandPathToAbs(filepath.Join("$UNSET", "code"))
		require.NoError(t, err)
		want := filepath.FromSlash("/code")
		if !filepath.IsAbs(want) {
			want = filepath.Join(home, want)
		}
		require.Equal(t, want, got)
	})

	t.Run("IgnoresHostEnv", func(t *testing.T) {
		t.Parallel()
		// Even though PATH is set in the host environment, an agent with an
		// isolated Environ() must not expand $PATH from the host.
		isolated := &agent{
			envInfo: &usershelltest.EnvInfo{
				Home: home,
				Env:  []string{"CUSTOM=custom"},
			},
		}
		got, err := isolated.expandPathToAbs(filepath.Join("$CUSTOM", "$PATH"))
		require.NoError(t, err)
		require.Equal(t, filepath.Join(home, "custom"), got)
	})
}

func TestInitialContextSourcesUsesEnvInfo(t *testing.T) {
	t.Parallel()

	home := platformAbsPath("injected", "home")
	sources := initialContextSources(
		usershelltest.HomeEnvInfo(home),
		agentcontextconfig.Config{InstructionsDirs: "~/.coder"},
		nil,
	)
	require.Contains(t, sources, agentcontext.Source{Path: filepath.Join(home, ".coder")})
}

type stubTokenClient struct {
	Client
	token string
}

func (c stubTokenClient) GetSessionToken() string {
	return c.token
}

func envSliceToMap(t *testing.T, env []string) map[string]string {
	t.Helper()
	m := make(map[string]string, len(env))
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		require.True(t, ok, "malformed env entry %q", entry)
		m[k] = v
	}
	return m
}

func TestUpdateCommandEnv(t *testing.T) {
	t.Parallel()

	scriptDataDir := t.TempDir()
	sessionHome := platformAbsPath("session", "home")
	sessionPath := platformAbsPath("session", "bin")
	fallbackPath := platformAbsPath("fallback", "bin")
	extraBin := platformAbsPath("extra", "bin")

	a := &agent{
		client: stubTokenClient{token: "test-token"},
		envInfo: &usershelltest.EnvInfo{
			Home: sessionHome,
			Env:  []string{"PATH=" + fallbackPath},
		},
		scriptRunner: agentscripts.New(agentscripts.Options{
			DataDirBase: scriptDataDir,
		}),
	}
	a.manifest.Store(&agentsdk.Manifest{
		EnvironmentVariables: map[string]string{
			"PATH":            fmt.Sprintf("%s%c$PATH", extraBin, filepath.ListSeparator),
			"EXPANDED_HOME":   "$HOME/sub",
			"EXPANDED_CUSTOM": "${CUSTOM}-value",
			"HOST_OVERRIDE":   "$USER/$LOGNAME/$SHELL",
			"DUP_CHECK":       "$DUP",
			"TOKEN_CHECK":     "$CODER_AGENT_TOKEN",
			"SIBLING_A":       "from-manifest",
			"SIBLING_B":       "$SIBLING_A",
			"CASE_CHECK":      "$USERPROFILE",
		},
	})
	secrets := []agentsdk.WorkspaceSecret{
		{EnvName: "RAW_SECRET", Value: []byte("p@ss$CUSTOM${HOME}")},
	}
	a.secrets.Store(&secrets)

	current := []string{
		"HOME=" + sessionHome,
		"Path=" + sessionPath,
		"PATH=" + sessionPath,
		"CUSTOM=from-session",
		"USER=session-user",
		"UserProfile=" + sessionHome,
		// Predefined keys present in current must neither replace the predefined
		// export nor leak into manifest expansion.
		"CODER_AGENT_TOKEN=stale-token",
		// Duplicate keys: expansion must agree with the exported value (first wins).
		"DUP=first",
		"DUP=second",
		// Intentionally omit LOGNAME and SHELL so host process values do not
		// leak into expansion.
	}

	updated, err := a.updateCommandEnv(current)
	require.NoError(t, err)

	got := envSliceToMap(t, updated)
	wantPath := fmt.Sprintf("%s%c%s%c%s",
		a.scriptRunner.ScriptBinDir(), filepath.ListSeparator,
		extraBin, filepath.ListSeparator,
		sessionPath,
	)
	if runtime.GOOS == "windows" {
		require.Equal(t, wantPath, got["Path"])
		_, hasUpperPath := got["PATH"]
		require.False(t, hasUpperPath, "Path and PATH must merge on Windows")
		require.Equal(t, sessionHome, got["CASE_CHECK"])
	} else {
		require.Equal(t, wantPath, got["PATH"])
		require.Equal(t, "", got["CASE_CHECK"])
	}
	require.Equal(t, sessionHome+"/sub", got["EXPANDED_HOME"])
	require.Equal(t, "from-session-value", got["EXPANDED_CUSTOM"])
	require.Equal(t, "session-user//", got["HOST_OVERRIDE"])
	require.Equal(t, got["DUP"], got["DUP_CHECK"])
	require.Equal(t, "first", got["DUP_CHECK"])
	// Predefined agent credentials and sibling manifest vars must not expand,
	// and the predefined CODER_AGENT_TOKEN export must not be overwritten.
	require.Equal(t, "test-token", got["CODER_AGENT_TOKEN"])
	require.Equal(t, "", got["TOKEN_CHECK"])
	require.Equal(t, "", got["SIBLING_B"])
	require.Equal(t, "p@ss$CUSTOM${HOME}", got["RAW_SECRET"])

	// When current omits PATH, fallback PATH from a.envInfo is applied before
	// manifest expansion so PATH=/extra:$PATH expands cleanly without a trailing
	// empty entry or leaking the host process PATH.
	updatedNoPath, err := a.updateCommandEnv([]string{"HOME=" + sessionHome})
	require.NoError(t, err)
	gotNoPath := envSliceToMap(t, updatedNoPath)
	require.Equal(t,
		fmt.Sprintf("%s%c%s%c%s", a.scriptRunner.ScriptBinDir(), filepath.ListSeparator, extraBin, filepath.ListSeparator, fallbackPath),
		gotNoPath["PATH"],
	)

	// When both current and a.envInfo omit PATH and the manifest does not set
	// PATH, the result contains only ScriptBinDir (no trailing separator).
	aEmpty := &agent{
		client:  stubTokenClient{token: "test-token"},
		envInfo: &usershelltest.EnvInfo{Home: sessionHome, Env: []string{}},
		scriptRunner: agentscripts.New(agentscripts.Options{
			DataDirBase: scriptDataDir,
		}),
	}
	aEmpty.manifest.Store(&agentsdk.Manifest{})
	updatedEmpty, err := aEmpty.updateCommandEnv([]string{"HOME=" + sessionHome})
	require.NoError(t, err)
	gotEmpty := envSliceToMap(t, updatedEmpty)
	require.Equal(t, aEmpty.scriptRunner.ScriptBinDir(), gotEmpty["PATH"])
}
