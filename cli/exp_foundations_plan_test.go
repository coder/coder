package cli_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// foundationEchoPlan is the answer of the echo provisioner to a Plan: one
// log line, then a plan with the diff and the resource changes.
func foundationEchoPlan(diff string, actions ...string) []*sdkproto.Response {
	return []*sdkproto.Response{
		{Type: &sdkproto.Response_Log{Log: &sdkproto.Log{Level: sdkproto.LogLevel_INFO, Output: "planning: " + diff}}},
		{Type: &sdkproto.Response_Plan{Plan: &sdkproto.PlanComplete{
			FoundationPlanFile: []byte("plan file"),
			FoundationPlanDiff: diff,
			FoundationPlanSummary: &sdkproto.FoundationPlanSummary{
				ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
					{Address: "terraform_data.network", Actions: actions},
				},
				OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
					{Name: "region", Actions: actions},
					{Name: "token", Actions: actions, Sensitive: true},
				},
			},
		}}},
	}
}

// foundationEchoResponses are the answers of the echo provisioner to the
// builds of a foundation. A Plan creates one resource and two outputs, and
// its Apply stores a state of the lineage and both outputs, one of them
// sensitive. A destroy Plan and a Destroy have answers of their own.
func foundationEchoResponses(t *testing.T, lineage string) *echo.Responses {
	t.Helper()
	return &echo.Responses{
		Parse:         echo.ParseComplete,
		ProvisionInit: echo.InitComplete,
		ProvisionPlan: foundationEchoPlan("the rendering", "create"),
		ProvisionApply: []*sdkproto.Response{{Type: &sdkproto.Response_Apply{Apply: &sdkproto.ApplyComplete{
			State: foundationEchoState(t, lineage, 1, 1),
			FoundationOutputs: []*sdkproto.FoundationOutput{
				{Name: "region", Type: []byte(`"string"`), Value: []byte(`"eu-north-1"`)},
				{Name: "token", Type: []byte(`"string"`), Value: []byte(`"secret-token"`), Sensitive: true},
			},
		}}}},
		ProvisionPlanMap: map[sdkproto.WorkspaceTransition][]*sdkproto.Response{
			sdkproto.WorkspaceTransition_DESTROY: foundationEchoPlan("the destroy rendering", "delete"),
		},
		ProvisionApplyMap: map[sdkproto.WorkspaceTransition][]*sdkproto.Response{
			sdkproto.WorkspaceTransition_DESTROY: {{Type: &sdkproto.Response_Apply{Apply: &sdkproto.ApplyComplete{
				State: foundationEchoState(t, lineage, 2, 0),
			}}}},
		},
	}
}

// echoFoundation inserts a foundation whose builds the echo provisioner
// runs, with a version named "first" that holds the responses. The routes
// create foundations for Terraform only.
func (f *foundationsCLI) echoFoundation(t *testing.T, responses *echo.Responses) codersdk.Foundation {
	t.Helper()
	inserted := dbgen.Foundation(t, f.db, database.Foundation{
		OrganizationID: f.orgID,
		Name:           testutil.GetRandomNameHyphenated(t),
		Provisioner:    database.ProvisionerTypeEcho,
		CreatedBy:      f.ownerID,
	})
	f.echoVersion(t, inserted.ID, "first", responses)
	foundation, err := f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, inserted.ID.String())
	require.NoError(t, err)
	return foundation
}

// echoVersion inserts a version of the foundation that holds the responses.
func (f *foundationsCLI) echoVersion(t *testing.T, foundationID uuid.UUID, name string, responses *echo.Responses) {
	t.Helper()
	files, err := echo.Tar(responses)
	require.NoError(t, err)
	file := dbgen.File(t, f.db, database.File{CreatedBy: f.ownerID, Hash: uuid.NewString(), Data: files})
	dbgen.FoundationVersion(t, f.db, database.FoundationVersion{
		FoundationID: foundationID,
		Name:         name,
		FileID:       file.ID,
		CreatedBy:    f.ownerID,
	})
}

// succeeded waits for the job of the build to complete, requires that it
// succeeded, and returns the build as it reads then.
func (f *foundationsCLI) succeeded(t *testing.T, foundation codersdk.Foundation, buildID uuid.UUID) codersdk.FoundationBuild {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	var build codersdk.FoundationBuild
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		var err error
		build, err = f.sdk.FoundationBuild(ctx, f.orgID, foundation.ID.String(), buildID.String())
		return assert.NoError(t, err) && build.Job.CompletedAt != nil
	}, testutil.IntervalFast)
	require.Equal(t, codersdk.ProvisionerJobSucceeded, build.Job.Status, build.Job.Error)
	return build
}

// applied plans and applies the latest version of the foundation through
// the API, and returns the Apply.
func (f *foundationsCLI) applied(t *testing.T, foundation codersdk.Foundation) codersdk.FoundationBuild {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	plan, err := f.sdk.CreateFoundationPlan(ctx, f.orgID, foundation.ID.String(), codersdk.CreateFoundationPlanRequest{})
	require.NoError(t, err)
	f.succeeded(t, foundation, plan.ID)
	apply, err := f.sdk.CreateFoundationApply(ctx, f.orgID, foundation.ID.String(), codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
	require.NoError(t, err)
	return f.succeeded(t, foundation, apply.ID)
}

func TestExpFoundationsPlan(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})

	t.Run("ShowsThePlan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
		// A running and two stopped workspaces of a template, which is then
		// attached.
		template := dbfake.WorkspaceBuild(t, f.db, database.WorkspaceTable{
			OwnerID:        f.ownerID,
			OrganizationID: f.orgID,
		}).Do().Template
		for range 2 {
			dbfake.WorkspaceBuild(t, f.db, database.WorkspaceTable{
				OwnerID:        f.ownerID,
				OrganizationID: f.orgID,
				TemplateID:     template.ID,
			}).Seed(database.WorkspaceBuild{TemplateVersionID: template.ActiveVersionID, Transition: database.WorkspaceTransitionStop}).Do()
		}
		_, err := f.sdk.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: foundation.ID})
		require.NoError(t, err)

		stdout, stderr, err := f.run(t, "plan", foundation.Name)
		require.NoError(t, err)
		assert.Contains(t, stdout, "planning: the rendering")
		assert.Contains(t, stdout, "Plan 1 of version \"first\".")
		assert.Contains(t, stdout, "\nthe rendering\n")
		assert.Contains(t, stdout, "1 to add, 0 to change, 0 to destroy. 2 outputs change.")
		assert.Equal(t, []string{template.Name, "yes", "3", "1", "2", "0"}, tableRow(t, stdout, template.Name))
		assert.Contains(t, stdout, fmt.Sprintf("coder exp foundations apply %s --plan 1 --org ", foundation.Name))
		assert.NotContains(t, stderr, "Destroy protection is off")
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
		f.applied(t, foundation)

		stdout, _, err := f.run(t, "plan", foundation.Name, "--destroy")
		require.NoError(t, err)
		assert.Contains(t, stdout, "Destroy plan 3 of version \"first\".")
		assert.Contains(t, stdout, "\nthe destroy rendering\n")
		assert.Contains(t, stdout, "0 to add, 0 to change, 1 to destroy. 2 outputs change.")
		assert.Contains(t, stdout, fmt.Sprintf("coder exp foundations destroy %s --plan 3 --org ", foundation.Name))
		plan, err := f.sdk.FoundationBuild(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), "3")
		require.NoError(t, err)
		assert.Equal(t, codersdk.FoundationPlanModeDestroy, plan.PlanMode)
	})

	t.Run("Version", func(t *testing.T) {
		t.Parallel()
		responses := foundationEchoResponses(t, uuid.NewString())
		foundation := f.echoFoundation(t, responses)
		f.echoVersion(t, foundation.ID, "second", responses)

		stdout, _, err := f.run(t, "plan", foundation.Name, "--version", "first")
		require.NoError(t, err)
		assert.Contains(t, stdout, "Plan 1 of version \"first\".")
	})

	t.Run("Failed", func(t *testing.T) {
		t.Parallel()
		responses := foundationEchoResponses(t, uuid.NewString())
		responses.ProvisionPlan = []*sdkproto.Response{{Type: &sdkproto.Response_Plan{Plan: &sdkproto.PlanComplete{Error: "the plan failed"}}}}
		foundation := f.echoFoundation(t, responses)

		_, _, err := f.run(t, "plan", foundation.Name)
		require.ErrorContains(t, err, "build 1 failed: the plan failed")
	})

	t.Run("DestroyProtectionOff", func(t *testing.T) {
		t.Parallel()
		foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
		_, err := f.sdk.UpdateFoundation(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), codersdk.UpdateFoundationRequest{PreventDestroyWithWorkspaces: ptr.Ref(false)})
		require.NoError(t, err)

		_, stderr, err := f.run(t, "plan", foundation.Name)
		require.NoError(t, err)
		assert.Contains(t, stderr, "Destroy protection is off for foundation \""+foundation.Name+"\".")
	})
}

// A Plan that no provisioner can take shows a warning, and a cancel ends the
// follow.
func TestExpFoundationsPlanNoProvisioner(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)
	foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
	ctx := testutil.Context(t, testutil.WaitLong)

	started := f.start(t, "plan", foundation.Name)
	started.output.ExpectMatch(ctx, "No provisioner that runs foundation builds matches build 1.")
	_, err := f.sdk.CancelFoundationBuild(ctx, f.orgID, foundation.ID.String(), "1", codersdk.CancelFoundationBuildOptions{})
	require.NoError(t, err)
	err = testutil.RequireReceive(ctx, t, started.errC)
	require.ErrorContains(t, err, "build 1 was canceled")
}
