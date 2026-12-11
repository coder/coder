//go:build linux || darwin

package terraform_test

import (
	"archive/tar"
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// The error of an archive that cannot be unpacked names the entry and no
// directory of the host.
func TestFoundationInit_Unpack(t *testing.T) {
	t.Parallel()

	// A directory of the archive has the name of a file before it.
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	require.NoError(t, writer.WriteHeader(&tar.Header{Name: "modules", Typeflag: tar.TypeReg, Mode: 0o600, Size: 1}))
	_, err := writer.Write([]byte("x"))
	require.NoError(t, err)
	require.NoError(t, writer.WriteHeader(&tar.Header{Name: "modules/", Typeflag: tar.TypeDir, Mode: 0o700}))
	require.NoError(t, writer.Close())

	_, api := setupProvisioner(t, nil)
	ctx := testutil.Context(t, testutil.WaitLong)
	sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
	defer sess.Close()

	require.NoError(t, sendInit(sess, archive.Bytes()))
	_, msg := readProvisionLog(t, sess)

	require.NotNil(t, msg.GetInit(), "got %T", msg.Type)
	require.Equal(t, `extract template archive: extract template source archive: mkdir "modules": mkdir modules: not a directory`, msg.GetInit().GetError())
}

// A foundation session runs in the workspace "default", and its log does
// not name the workspace that the environment of the provisioner selects.
// The log of a template session names it.
//
//nolint:paralleltest // It sets the environment of the process.
func TestFoundationInit_WorkspaceNotLogged(t *testing.T) {
	t.Setenv("TF_WORKSPACE", "other")
	// The log of either session names the other variables of Terraform.
	t.Setenv("TF_INPUT", "0")
	const input = "terraform environment variable: TF_INPUT=0"

	for _, tc := range []struct {
		name   string
		config *proto.Config
		logged bool
	}{
		{name: "Foundation", config: &proto.Config{FoundationBuild: true}},
		{name: "Template", config: &proto.Config{}, logged: true},
	} {
		//nolint:paralleltest // See above.
		t.Run(tc.name, func(t *testing.T) {
			_, api := setupProvisioner(t, nil)
			ctx := testutil.Context(t, testutil.WaitLong)
			sess := configure(ctx, t, api, tc.config)
			defer sess.Close()

			require.NoError(t, sendInit(sess, testutil.CreateTar(t, foundationNetwork("10.0.0.0/16"))))
			log, msg := readProvisionLog(t, sess)
			require.NotNil(t, msg.GetInit(), "got %T", msg.Type)
			require.Empty(t, msg.GetInit().GetError())
			require.Contains(t, log, input)
			if tc.logged {
				require.Contains(t, log, "terraform environment variable: TF_WORKSPACE=other")
				return
			}
			require.NotContains(t, log, "TF_WORKSPACE")

			// The Plan of the session does not name it either.
			require.NoError(t, sess.Send(&proto.Request{Type: &proto.Request_Plan{Plan: planRequest(proto.WorkspaceTransition_START)}}))
			log, msg = readProvisionLog(t, sess)
			require.NotNil(t, msg.GetPlan(), "got %T", msg.Type)
			require.Empty(t, msg.GetPlan().GetError())
			require.NotContains(t, log, "TF_WORKSPACE")
			require.Contains(t, log, input)
		})
	}
}
