package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/testutil"
)

func TestExpFoundationsPush(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)

	// versionNamed returns the version of the foundation with the name, or
	// fails the test.
	versionNamed := func(t *testing.T, foundation codersdk.Foundation, name string) codersdk.FoundationVersion {
		t.Helper()
		versions, err := f.sdk.FoundationVersions(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), codersdk.Pagination{})
		require.NoError(t, err)
		for _, version := range versions {
			if version.Name == name {
				return version
			}
		}
		require.FailNowf(t, "no version", "version %q of foundation %q", name, foundation.Name)
		return codersdk.FoundationVersion{}
	}

	t.Run("Directory", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
		directory := clitest.CreateTemplateVersionSource(t, &echo.Responses{})

		stdout, stderr, err := f.run(t, "push", foundation.Name, "-d", directory, "--name", "first", "--message", "The first version.", "--yes")
		require.NoError(t, err)
		assert.Contains(t, stdout, "Version \"first\" of foundation \""+foundation.Name+"\" pushed.")
		assert.NotContains(t, stderr, ".terraform.lock.hcl")
		assert.Equal(t, "The first version.", versionNamed(t, foundation, "first").Message)
	})

	t.Run("TarOnStdin", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
		archive, err := echo.Tar(&echo.Responses{})
		require.NoError(t, err)
		// The archive holds no lock file, and there is no prompt to answer.
		inv, root := clitest.New(t, "exp", "foundations", "push", foundation.Name, "-d", "-", "--name", "from-stdin")
		clitest.SetupConfig(t, f.admin, root)
		var stderr bytes.Buffer
		inv.Stdin = bytes.NewReader(archive)
		inv.Stderr = &stderr
		require.NoError(t, inv.WithContext(testutil.Context(t, testutil.WaitLong)).Run())
		assert.NotContains(t, stderr.String(), ".terraform.lock.hcl")
		versionNamed(t, foundation, "from-stdin")
	})

	t.Run("NoLockFile", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
		directory := clitest.CreateTemplateVersionSource(t, &echo.Responses{})
		require.NoError(t, os.Remove(filepath.Join(directory, ".terraform.lock.hcl")))

		_, stderr, err := f.run(t, "push", foundation.Name, "-d", directory, "--name", "unlocked", "--yes")
		require.NoError(t, err)
		assert.Contains(t, stderr, "No .terraform.lock.hcl file found.")

		_, stderr, err = f.run(t, "push", foundation.Name, "-d", directory, "--name", "ignored", "--ignore-lockfile", "--yes")
		require.NoError(t, err)
		assert.NotContains(t, stderr, ".terraform.lock.hcl")
	})
}

func TestExpFoundationsVersions(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)
	foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
	directory := clitest.CreateTemplateVersionSource(t, &echo.Responses{})
	// Pushed in this order, so that newest first is not the order of the
	// names.
	for _, name := range []string{"first", "second"} {
		_, _, err := f.run(t, "push", foundation.Name, "-d", directory, "--name", name, "--yes")
		require.NoError(t, err)
	}

	stdout, _, err := f.run(t, "versions", foundation.Name)
	require.NoError(t, err)
	newer := bytes.Index([]byte(stdout), []byte("second"))
	older := bytes.Index([]byte(stdout), []byte("first"))
	require.NotEqual(t, -1, newer, stdout)
	require.NotEqual(t, -1, older, stdout)
	assert.Less(t, newer, older, "the newest version comes first:\n%s", stdout)
}
