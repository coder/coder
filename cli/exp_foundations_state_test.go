package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

func TestExpFoundationsStatePull(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})
	lineage := uuid.NewString()
	foundation := f.echoFoundation(t, foundationEchoResponses(t, lineage))
	f.applied(t, foundation)
	want := foundationEchoState(t, lineage, 1, 1)

	t.Run("File", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "state.json")

		stdout, stderr, err := f.run(t, "state", "pull", foundation.Name, path)
		require.NoError(t, err)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "State of build 2 (")
		assert.Contains(t, stderr, "Pass --from-build 2 to state push.")
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(got))
		if runtime.GOOS != "windows" {
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
	})

	t.Run("Stdout", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{{"state", "pull", foundation.Name}, {"state", "pull", foundation.Name, "-"}} {
			stdout, stderr, err := f.run(t, args...)
			require.NoError(t, err)
			assert.JSONEq(t, string(want), stdout)
			assert.Contains(t, stderr, "State of build 2 (")
		}
	})

	t.Run("MayBeIncomplete", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		responses := foundationEchoResponses(t, uuid.NewString())
		incomplete := f.echoFoundation(t, responses)
		f.applied(t, incomplete)
		// A second Apply fails and returns no state.
		responses.ProvisionApply = []*sdkproto.Response{{Type: &sdkproto.Response_Apply{Apply: &sdkproto.ApplyComplete{Error: "the apply failed"}}}}
		f.echoVersion(t, incomplete.ID, "second", responses)
		plan := f.planned(t, incomplete, codersdk.CreateFoundationPlanRequest{})
		apply, err := f.sdk.CreateFoundationApply(ctx, f.orgID, incomplete.ID.String(), codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
		require.NoError(t, err)
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			build, err := f.sdk.FoundationBuild(ctx, f.orgID, incomplete.ID.String(), apply.ID.String())
			return assert.NoError(t, err) && build.Job.Status == codersdk.ProvisionerJobFailed
		}, testutil.IntervalFast)

		_, stderr, err := f.run(t, "state", "pull", incomplete.Name)
		require.NoError(t, err)
		assert.Contains(t, stderr, "The state of foundation \""+incomplete.Name+"\" may be incomplete")
	})
}

func TestExpFoundationsStatePush(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})

	// stateFile writes the state to a new file and returns its path.
	stateFile := func(t *testing.T, state []byte) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "state.json")
		require.NoError(t, os.WriteFile(path, state, 0o600))
		return path
	}

	t.Run("FromBuild", func(t *testing.T) {
		t.Parallel()
		lineage := uuid.NewString()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, lineage))
		f.applied(t, foundation)
		edited := foundationEchoState(t, lineage, 2, 1)

		stdout, stderr, err := f.run(t, "state", "push", foundation.Name, stateFile(t, edited), "--from-build", "2")
		require.NoError(t, err)
		assert.Contains(t, stderr, "State of foundation \""+foundation.Name+"\" replaced; build 3 holds it.")
		assert.Contains(t, stdout, "Plan 3 of version \"first\".")
		assert.Contains(t, stdout, "coder exp foundations apply "+foundation.Name+" --plan 3")
		state, buildID, err := f.sdk.FoundationState(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String())
		require.NoError(t, err)
		assert.JSONEq(t, string(edited), string(state))
		plan, err := f.sdk.FoundationBuild(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), "3")
		require.NoError(t, err)
		assert.Equal(t, plan.ID, buildID)
	})

	t.Run("NeedsFromBuild", func(t *testing.T) {
		t.Parallel()
		lineage := uuid.NewString()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, lineage))
		f.applied(t, foundation)

		_, _, err := f.run(t, "state", "push", foundation.Name, stateFile(t, foundationEchoState(t, lineage, 2, 1)))
		require.ErrorContains(t, err, "pass --from-build")
		assert.Equal(t, 2, f.buildCount(t, foundation))
	})

	t.Run("FromAnotherBuild", func(t *testing.T) {
		t.Parallel()
		lineage := uuid.NewString()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, lineage))
		f.applied(t, foundation)

		_, _, err := f.run(t, "state", "push", foundation.Name, stateFile(t, foundationEchoState(t, lineage, 2, 1)), "--from-build", "1")
		require.ErrorContains(t, err, "is on build 2, not build 1")
		assert.Equal(t, 2, f.buildCount(t, foundation))
	})

	t.Run("VersionWithoutState", func(t *testing.T) {
		t.Parallel()
		responses := foundationEchoResponses(t, uuid.NewString())
		foundation := f.echoFoundation(t, responses)
		f.echoVersion(t, foundation.ID, "second", responses)

		stdout, _, err := f.run(t, "state", "push", foundation.Name, stateFile(t, foundationEchoState(t, uuid.NewString(), 1, 1)), "--version", "first")
		require.NoError(t, err)
		assert.Contains(t, stdout, "Plan 1 of version \"first\".")
	})

	t.Run("ForceAnotherLineage", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
		f.applied(t, foundation)

		_, stderr, err := f.run(t, "state", "push", foundation.Name, stateFile(t, foundationEchoState(t, uuid.NewString(), 1, 1)), "--from-build", "2", "--force")
		require.NoError(t, err)
		assert.Contains(t, stderr, "replaced; build 3 holds it.")
	})
}

// The pushed state is the current state as soon as the push answers, before
// a provisioner runs its Plan.
func TestExpFoundationsStatePushBeforeItsPlanRuns(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
	f.withManagedResourceState(t, foundation)
	pushed := foundationEchoState(t, uuid.NewString(), 1, 1)
	path := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, os.WriteFile(path, pushed, 0o600))

	// No provisioner runs foundation builds, so the Plan of the push stays
	// queued.
	started := f.start(t, "state", "push", foundation.Name, path, "--from-build", "1", "--force")
	started.output.ExpectMatch(ctx, "replaced; build 2 holds it.")

	stdout, _, err := f.run(t, "state", "pull", foundation.Name)
	require.NoError(t, err)
	assert.JSONEq(t, string(pushed), stdout)

	_, err = f.sdk.CancelFoundationBuild(ctx, f.orgID, foundation.ID.String(), "2", codersdk.CancelFoundationBuildOptions{})
	require.NoError(t, err)
	err = testutil.RequireReceive(ctx, t, started.errC)
	require.ErrorContains(t, err, "the pushed state stays the current state of foundation")
}
