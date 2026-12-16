package cli_test

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/codersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// planned creates a Plan of the foundation through the API and returns it
// once it succeeded.
func (f *foundationsCLI) planned(t *testing.T, foundation codersdk.Foundation, req codersdk.CreateFoundationPlanRequest) codersdk.FoundationBuild {
	t.Helper()
	plan, err := f.sdk.CreateFoundationPlan(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), req)
	require.NoError(t, err)
	return f.succeeded(t, foundation, plan.ID)
}

// buildCount returns the number of builds of the foundation.
func (f *foundationsCLI) buildCount(t *testing.T, foundation codersdk.Foundation) int {
	t.Helper()
	builds, err := f.sdk.FoundationBuilds(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), codersdk.Pagination{})
	require.NoError(t, err)
	return len(builds)
}

func TestExpFoundationsApply(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})

	t.Run("WithPlan", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
		f.planned(t, foundation, codersdk.CreateFoundationPlanRequest{})

		stdout, stderr, err := f.run(t, "apply", foundation.Name, "--plan", "1")
		require.NoError(t, err)
		assert.Contains(t, stderr, "Applying plan 1 of version \"first\", created by ")
		assert.Contains(t, stdout, "Foundation \""+foundation.Name+"\" applied in build 2.")
		apply, err := f.sdk.FoundationBuild(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), "2")
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationBuildActionApply, apply.Action)
		assert.Equal(t, codersdk.ProvisionerJobSucceeded, apply.Job.Status)

		// The Apply is no plan to apply.
		_, _, err = f.run(t, "apply", foundation.Name, "--plan", "2")
		require.ErrorContains(t, err, "(apply) is not a plan to apply")
		assert.Equal(t, 2, f.buildCount(t, foundation))
	})

	t.Run("PlansShowsAndApplies", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))

		stdout, _, err := f.run(t, "apply", foundation.Name, "--yes")
		require.NoError(t, err)
		assert.Contains(t, stdout, "Plan 1 of version \"first\".")
		assert.Contains(t, stdout, "\nthe rendering\n")
		assert.Contains(t, stdout, "Foundation \""+foundation.Name+"\" applied in build 2.")
	})

	t.Run("EmptyAnswerAppliesNothing", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))

		output, err := f.runAnswering(t, "Apply plan 1 to foundation", "", "apply", foundation.Name)
		require.ErrorIs(t, err, cliui.ErrCanceled)
		assert.Contains(t, output, "Plan 1 is kept. Run it with: coder exp foundations apply "+foundation.Name+" --plan 1")
		assert.Equal(t, 1, f.buildCount(t, foundation))
	})

	t.Run("NoAnswerOnStdin", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))

		// The invocation's stdin is empty.
		_, stderr, err := f.run(t, "apply", foundation.Name)
		require.ErrorContains(t, err, "no answer on stdin; pass --yes")
		assert.Contains(t, stderr, "Plan 1 is kept.")
		assert.Equal(t, 1, f.buildCount(t, foundation))
	})
}

// An interrupt while an Apply is followed leaves the Apply running. The test
// has a deployment of its own: its Apply holds the provisioner until it is
// canceled.
func TestExpFoundationsApplyInterrupt(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})
	ctx := testutil.Context(t, testutil.WaitLong)
	responses := foundationEchoResponses(t, uuid.NewString())
	// The Apply runs until it is canceled.
	responses.ProvisionApply = []*sdkproto.Response{{Type: &sdkproto.Response_Log{Log: &sdkproto.Log{Level: sdkproto.LogLevel_INFO, Output: "applying"}}}}
	foundation := f.echoFoundation(t, responses)
	f.planned(t, foundation, codersdk.CreateFoundationPlanRequest{})
	// The Apply holds the provisioner of the deployment until it is
	// canceled.
	t.Cleanup(func() {
		_, _ = f.sdk.CancelFoundationBuild(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), "2", codersdk.CancelFoundationBuildOptions{})
	})

	interrupts := make(chan context.CancelFunc, 1)
	inv, root := clitest.New(t, "exp", "foundations", "apply", foundation.Name, "--plan", "1")
	clitest.SetupConfig(t, f.admin, root)
	inv = inv.WithTestSignalNotifyContext(t, func(parent context.Context, _ ...os.Signal) (context.Context, context.CancelFunc) {
		signalCtx, interrupt := context.WithCancel(parent)
		interrupts <- interrupt
		return signalCtx, interrupt
	})
	errC := make(chan error, 1)
	go func() {
		errC <- inv.WithContext(ctx).Run()
	}()
	interrupt := testutil.RequireReceive(ctx, t, interrupts)
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		apply, err := f.sdk.FoundationBuild(ctx, f.orgID, foundation.ID.String(), "2")
		return err == nil && apply.Job.Status == codersdk.ProvisionerJobRunning
	}, testutil.IntervalFast)
	interrupt()

	err := testutil.RequireReceive(ctx, t, errC)
	require.ErrorContains(t, err, "interrupted; build 2 goes on. Cancel it with: coder exp foundations cancel "+foundation.Name+" 2")
	apply, err := f.sdk.FoundationBuild(ctx, f.orgID, foundation.ID.String(), "2")
	require.NoError(t, err)
	assert.Equal(t, codersdk.ProvisionerJobRunning, apply.Job.Status)
	assert.Nil(t, apply.Job.CanceledAt)
}

func TestExpFoundationsDestroy(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})

	t.Run("PlansShowsAndDestroys", func(t *testing.T) {
		t.Parallel()
		responses := foundationEchoResponses(t, uuid.NewString())
		foundation := f.echoFoundation(t, responses)
		f.applied(t, foundation)
		// The destroy Plan runs the version that holds the state, not the
		// latest.
		f.echoVersion(t, foundation.ID, "second", responses)

		stdout, _, err := f.run(t, "destroy", foundation.Name, "--yes")
		require.NoError(t, err)
		assert.Contains(t, stdout, "Destroy plan 3 of version \"first\".")
		assert.Contains(t, stdout, "\nthe destroy rendering\n")
		assert.Contains(t, stdout, "Foundation \""+foundation.Name+"\" destroyed in build 4.")
		destroyed, err := f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String())
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationStatusDestroyed, destroyed.Status)
	})

	t.Run("WithPlan", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
		f.applied(t, foundation)
		f.planned(t, foundation, codersdk.CreateFoundationPlanRequest{PlanMode: codersdk.FoundationPlanModeDestroy})

		stdout, stderr, err := f.run(t, "destroy", foundation.Name, "--plan", "3")
		require.NoError(t, err)
		assert.Contains(t, stderr, "Destroying with plan 3 of version \"first\", created by ")
		assert.Contains(t, stdout, "Foundation \""+foundation.Name+"\" destroyed in build 4.")
	})

	t.Run("BlockedPlanStopsBeforeThePrompt", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
		f.applied(t, foundation)
		template := dbfake.WorkspaceBuild(t, f.db, database.WorkspaceTable{
			OwnerID:        f.ownerID,
			OrganizationID: f.orgID,
		}).Do().Template
		_, err := f.sdk.UpdateTemplateFoundation(testutil.Context(t, testutil.WaitShort), template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: foundation.ID})
		require.NoError(t, err)

		// The invocation has no stdin to answer a prompt.
		stdout, _, err := f.run(t, "destroy", foundation.Name)
		require.ErrorContains(t, err, "plan 3 cannot be applied")
		assert.Contains(t, stdout, "This plan cannot be applied: destroy protection is on")
		assert.NotContains(t, stdout, "Destroy the resources of foundation")
		assert.Equal(t, 3, f.buildCount(t, foundation))
	})
}
