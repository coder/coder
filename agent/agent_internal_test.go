package agent

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/agent/agentcontext"
	"github.com/coder/coder/v2/agent/agentcontextconfig"
	"github.com/coder/coder/v2/agent/usershell"
	"github.com/coder/coder/v2/codersdk"
	agentsdk "github.com/coder/coder/v2/codersdk/agentsdk"
)

type testEnvInfo struct {
	usershell.SystemEnvInfo
	home    string
	homeErr error
	environ []string
}

func (e testEnvInfo) HomeDir() (string, error) {
	if e.homeErr != nil {
		return "", e.homeErr
	}
	return e.home, nil
}

func (e testEnvInfo) Environ() []string {
	return e.environ
}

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
		envInfo: testEnvInfo{
			home: home,
			environ: []string{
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
			envInfo: testEnvInfo{
				home:    home,
				environ: nil,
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
			envInfo: testEnvInfo{
				home:    home,
				environ: []string{"CUSTOM=custom"},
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
		testEnvInfo{home: home},
		agentcontextconfig.Config{InstructionsDirs: "~/.coder"},
		nil,
	)
	require.Contains(t, sources, agentcontext.Source{Path: filepath.Join(home, ".coder")})
}
