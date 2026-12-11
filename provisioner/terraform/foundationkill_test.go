//go:build linux || darwin

package terraform_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// killedApply has a foundation session apply with the fake Terraform in the
// mode, kills the apply at the log line, and returns the answer.
func killedApply(ctx context.Context, t *testing.T, mode, arg, logLine string) *proto.ApplyComplete {
	t.Helper()

	_, api := setupProvisioner(t, &provisionerServeOptions{
		binaryPath: fakeFoundationTerraform(t, mode, arg),
	})
	sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
	defer sess.Close()
	require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

	err := sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{FoundationPlanFile: []byte("plan file")}}})
	require.NoError(t, err)
	requireLog(t, sess, logLine)
	err = sess.Send(&proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{Kill: true}}})
	require.NoError(t, err)

	_, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetApply(), "got %T", msg.Type)
	return msg.GetApply()
}

// Terraform writes its state file in place. An apply that is killed while
// the file is cut or partly written answers with a whole state: the kill
// waits for the write to end.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_KillDuringStateWrite(t *testing.T) {
	for _, tc := range []struct {
		name string
		// logLine is what the fake Terraform logs before the kill.
		logLine string
	}{
		{name: "Cut", logLine: "cut 2"},
		{name: "PartlyWritten", logLine: "partial 2"},
		{name: "Whole", logLine: "written 2"},
	} {
		//nolint:paralleltest // See above.
		t.Run(tc.name, func(t *testing.T) {
			applied := killedApply(testutil.Context(t, testutil.WaitLong), t, "statecut", "0.3", tc.logLine)

			require.Contains(t, applied.GetError(), "killed on request")
			require.NotContains(t, applied.GetError(), "incomplete")
			var state struct {
				Version int `json:"version"`
				Serial  int `json:"serial"`
			}
			require.NoError(t, json.Unmarshal(applied.GetState(), &state), "the state is %q", applied.GetState())
			require.Equal(t, 4, state.Version)
			// The write that was under way at the kill has ended.
			require.GreaterOrEqual(t, state.Serial, 2)
		})
	}
}

// The kill of an apply waits for the state file for a bounded time. A file
// that is still cut then is not returned, and the error says so.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_KillWithStateFileCut(t *testing.T) {
	// The fake Terraform leaves the file cut for far longer than the kill
	// waits.
	applied := killedApply(testutil.Context(t, testutil.WaitSuperLong), t, "statecut", "60", "cut 1")

	require.Contains(t, applied.GetError(), "killed on request")
	require.Contains(t, applied.GetError(), "the state file was incomplete when Terraform was killed")
	require.Empty(t, applied.GetState())
}

// An apply that started with no state is killed at once while Terraform has
// not written its state yet: there is no state file to wait for.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_KillBeforeFirstStateWrite(t *testing.T) {
	// The fake Terraform writes its state far later than the kill waits.
	applied := killedApply(testutil.Context(t, testutil.WaitLong), t, "statelock", "60", "first_resource")

	require.Contains(t, applied.GetError(), "killed on request")
	require.NotContains(t, applied.GetError(), "incomplete")
	require.Empty(t, applied.GetState())
}

// The wait of a kill also ends when Terraform is gone. A state file that is
// cut or partly written then is not returned, and the error says so.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_KillWithTerraformGone(t *testing.T) {
	for _, tc := range []struct {
		name string
		// left is what the fake Terraform leaves in the state file.
		left string
	}{
		{name: "Cut"},
		{name: "PartlyWritten", left: `{"version": 4,`},
	} {
		//nolint:paralleltest // See above.
		t.Run(tc.name, func(t *testing.T) {
			applied := killedApply(testutil.Context(t, testutil.WaitLong), t, "statecutexit", tc.left, "cut")

			require.Contains(t, applied.GetError(), "the state file was incomplete when Terraform was killed")
			require.Empty(t, applied.GetState())
		})
	}
}

// Only the apply of a foundation session runs without Terraform's lock on
// the state.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestApply_StateLock(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config *proto.Config
		// plan is set for a session that applies what it planned itself.
		plan        bool
		request     *proto.ApplyRequest
		wantLockOff bool
	}{
		{
			name:        "FoundationSession",
			config:      &proto.Config{FoundationBuild: true},
			request:     &proto.ApplyRequest{FoundationPlanFile: []byte("plan file")},
			wantLockOff: true,
		},
		{
			name:    "TemplateSession",
			config:  &proto.Config{},
			plan:    true,
			request: &proto.ApplyRequest{Metadata: &proto.Metadata{}},
		},
	} {
		//nolint:paralleltest // See above.
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutil.Context(t, testutil.WaitLong)
			_, api := setupProvisioner(t, &provisionerServeOptions{
				binaryPath: fakeFoundationTerraform(t, "applyargs", ""),
			})
			sess := configure(ctx, t, api, tc.config)
			defer sess.Close()
			require.Empty(t, foundationInit(t, sess, nil, nil).GetError())
			if tc.plan {
				require.NoError(t, sendPlan(sess, proto.WorkspaceTransition_START))
				_, msg := readProvisionLog(t, sess)
				require.NotNil(t, msg.GetPlan(), "got %T", msg.Type)
				require.Empty(t, msg.GetPlan().GetError())
			}

			err := sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: tc.request}})
			require.NoError(t, err)
			log, msg := readProvisionLog(t, sess)
			require.NotNil(t, msg.GetApply(), "got %T", msg.Type)
			require.Empty(t, msg.GetApply().GetError())

			// The fake Terraform logs the arguments of its apply.
			_, arguments, logged := strings.Cut(log, "apply arguments: ")
			require.True(t, logged, "the log is %q", log)
			if tc.wantLockOff {
				require.Contains(t, arguments, " -lock=false ")
			} else {
				require.NotContains(t, arguments, "-lock=")
			}
		})
	}
}

// The state file of a foundation session is read as a regular file only:
// the apply fails for anything else at its path, and returns nothing of it.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_StateFileNotRegular(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.json")
	require.NoError(t, os.WriteFile(outside, []byte(`{"marker": "outside-the-session"}`), 0o600))

	for _, tc := range []struct {
		name string
		// mode and arg are those of the fake Terraform, whose apply ends
		// well.
		mode, arg string
	}{
		{name: "FIFO", mode: "statefifo"},
		{name: "Link", mode: "statelink", arg: outside},
	} {
		//nolint:paralleltest // See above.
		t.Run(tc.name, func(t *testing.T) {
			_, api := setupProvisioner(t, &provisionerServeOptions{
				binaryPath: fakeFoundationTerraform(t, tc.mode, tc.arg),
			})

			applied, log := foundationApply(t, api, nil, nil, []byte("plan file"))

			require.Equal(t, `read statefile "terraform.tfstate": the state file is not a regular file`, applied.GetError())
			require.Empty(t, applied.GetState())
			require.NotContains(t, log, "outside-the-session")
		})
	}
}
