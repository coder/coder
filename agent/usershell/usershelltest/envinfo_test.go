package usershelltest_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/agent/usershell"
	"github.com/coder/coder/v2/agent/usershell/usershelltest"
)

func envLookupAll(environ []string, key string) []string {
	var vals []string
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if runtime.GOOS == "windows" {
			if strings.EqualFold(k, key) {
				vals = append(vals, v)
			}
		} else if k == key {
			vals = append(vals, v)
		}
	}
	return vals
}

func TestHomeEnvInfo(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	ei := usershelltest.HomeEnvInfo(home)

	gotHome, err := ei.HomeDir()
	require.NoError(t, err)
	require.Equal(t, home, gotHome)

	u, err := ei.User()
	require.NoError(t, err)
	require.NotNil(t, u)
	require.Equal(t, home, u.HomeDir)

	sysUser, err := usershell.SystemEnvInfo{}.User()
	require.NoError(t, err)
	require.Equal(t, sysUser.Username, u.Username)

	environ := ei.Environ()
	require.Equal(t, []string{home}, envLookupAll(environ, "HOME"))
	if runtime.GOOS == "windows" {
		require.Equal(t, []string{home}, envLookupAll(environ, "USERPROFILE"))
	}
	require.Equal(t, environ, ei.Environ())
}

func TestEnvInfo_Overrides(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	ei := &usershelltest.EnvInfo{
		Home:      home,
		ExtraEnv:  []string{"EXTRA_FOO=bar", "EXTRA_DUP=1", "EXTRA_DUP=2"},
		ShellPath: "/bin/sh",
		ModifyCmd: func(name string, args ...string) (string, []string) {
			return "wrapped:" + name, append([]string{"-x"}, args...)
		},
	}

	gotHome, err := ei.HomeDir()
	require.NoError(t, err)
	require.Equal(t, home, gotHome)

	gotUser, err := ei.User()
	require.NoError(t, err)
	require.Equal(t, home, gotUser.HomeDir)

	gotShell, err := ei.Shell("alice")
	require.NoError(t, err)
	require.Equal(t, "/bin/sh", gotShell)

	cmd, args := ei.ModifyCommand("echo", "hi")
	require.Equal(t, "wrapped:echo", cmd)
	require.Equal(t, []string{"-x", "hi"}, args)

	environ := ei.Environ()
	require.Equal(t, []string{home}, envLookupAll(environ, "HOME"))
	if runtime.GOOS == "windows" {
		require.Equal(t, []string{home}, envLookupAll(environ, "USERPROFILE"))
	}
	require.Equal(t, []string{"bar"}, envLookupAll(environ, "EXTRA_FOO"))
	require.Equal(t, []string{"1", "2"}, envLookupAll(environ, "EXTRA_DUP"))
}

func TestEnvInfo_HomeErr(t *testing.T) {
	t.Parallel()

	sentinel := xerrors.New("no home")
	ei := &usershelltest.EnvInfo{
		Home:    t.TempDir(),
		HomeErr: sentinel,
	}

	got, err := ei.HomeDir()
	require.ErrorIs(t, err, sentinel)
	require.Empty(t, got)
}

func TestEnvInfo_ExplicitEnv(t *testing.T) {
	t.Parallel()

	t.Run("EmptySlice", func(t *testing.T) {
		t.Parallel()
		ei := &usershelltest.EnvInfo{
			Home:     t.TempDir(),
			Env:      []string{},
			ExtraEnv: []string{"IGNORED=1"},
		}
		require.Empty(t, ei.Environ())
		require.NotNil(t, ei.Environ())
	})

	t.Run("Cloned", func(t *testing.T) {
		t.Parallel()
		ei := &usershelltest.EnvInfo{
			Home:     t.TempDir(),
			Env:      []string{"FOO=bar"},
			ExtraEnv: []string{"IGNORED=1"},
		}
		got := ei.Environ()
		require.Equal(t, []string{"FOO=bar"}, got)
		got[0] = "FOO=mutated"
		require.Equal(t, []string{"FOO=bar"}, ei.Environ())
	})
}

func TestEnvInfo_ExtraEnvWithoutHome(t *testing.T) {
	t.Parallel()

	ei := &usershelltest.EnvInfo{
		ExtraEnv: []string{"EXTRA_ONLY=yes"},
	}
	environ := ei.Environ()
	require.Equal(t, []string{"yes"}, envLookupAll(environ, "EXTRA_ONLY"))
}
