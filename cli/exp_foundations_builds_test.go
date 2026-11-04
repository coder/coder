package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionerd"
	provisionerdproto "github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/coder/v2/testutil/expecter"
)

// foundationBuildTags route foundation builds to the Terraform-typed echo
// daemons that newFoundationBuildsCLITestEnv starts.
var foundationBuildTags = map[string]string{"pool": "foundations"}

// newFoundationBuildsCLITestEnv starts coderd with an echo provisioner for
// templates and workspaces, and Terraform-typed echo provisioners for
// foundation builds, which always use the Terraform provisioner.
func newFoundationBuildsCLITestEnv(t *testing.T) foundationsCLITestEnv {
	t.Helper()
	// Seed data directly in the database, bypassing dbauthz, which
	// coderdtest.NewWithDatabase would return.
	db, pubsub := dbtestutil.NewDB(t)
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   pubsub,
		IncludeProvisionerDaemon: true,
		DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
			dv.Experiments = []string{string(codersdk.ExperimentFoundations)}
		}),
	})
	owner := coderdtest.CreateFirstUser(t, client)
	// Subtests share the daemons, so run two to keep builds from queuing
	// behind each other for long.
	for i := range 2 {
		startFoundationEchoDaemon(t, api, fmt.Sprintf("foundations-%d", i))
	}
	return foundationsCLITestEnv{
		client: client,
		exp:    codersdk.NewExperimentalClient(client),
		db:     db,
		owner:  owner,
	}
}

// startFoundationEchoDaemon starts an in-memory provisioner daemon that takes
// Terraform jobs with foundationBuildTags and runs them on the echo
// provisioner.
func startFoundationEchoDaemon(t *testing.T, api *coderd.API, name string) {
	t.Helper()

	workDir := t.TempDir()
	echoClient, echoServer := drpcsdk.MemTransportPipe()
	serveCtx, cancelServe := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = echo.Serve(serveCtx, &provisionersdk.ServeOptions{
			Listener:      echoServer,
			WorkDirectory: workDir,
			Logger:        testutil.Logger(t).Named(name + "-echo"),
		})
	}()
	t.Cleanup(func() {
		_ = echoClient.Close()
		_ = echoServer.Close()
		cancelServe()
		<-served
	})

	connected := make(chan struct{})
	daemon := provisionerd.New(func(dialCtx context.Context) (provisionerdproto.DRPCProvisionerDaemonClient, error) {
		return api.CreateInMemoryTaggedProvisionerDaemon(dialCtx, name, []codersdk.ProvisionerType{codersdk.ProvisionerTypeTerraform}, foundationBuildTags)
	}, &provisionerd.Options{
		Logger:         testutil.Logger(t).Named(name),
		UpdateInterval: 250 * time.Millisecond,
		Connector: provisionerd.LocalProvisioners{
			string(codersdk.ProvisionerTypeTerraform): sdkproto.NewDRPCProvisionerClient(echoClient),
		},
		InitConnectionCh: connected,
	})
	closer := coderdtest.NewProvisionerDaemonCloser(daemon)
	t.Cleanup(func() {
		_ = closer.Close()
	})
	testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, connected)
}

// foundationTerraformState returns a minimal Terraform state file.
func foundationTerraformState(lineage string, serial int) string {
	return fmt.Sprintf(`{"version": 4, "terraform_version": "1.9.0", "serial": %d, "lineage": %q, "outputs": {}, "resources": []}`, serial, lineage)
}

// foundationPlanResponses returns echo plan responses with a log line and
// the given plan summary. The log opens the Plan's stage in the CLI's build
// output.
func foundationPlanResponses(summary *sdkproto.FoundationPlanSummary) []*sdkproto.Response {
	return []*sdkproto.Response{
		{Type: &sdkproto.Response_Log{Log: &sdkproto.Log{
			Level:  sdkproto.LogLevel_INFO,
			Output: "Terraform planned the changes.",
		}}},
		{Type: &sdkproto.Response_Plan{Plan: &sdkproto.PlanComplete{
			FoundationPlanSummary: summary,
		}}},
	}
}

// foundationEchoResponses returns echo responses for a foundation whose Plan
// creates a namespace, and whose Apply returns the given state and a
// namespace output.
func foundationEchoResponses(state string) *echo.Responses {
	return &echo.Responses{
		ProvisionPlan: foundationPlanResponses(&sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{{
				Address: "kubernetes_namespace.shared",
				Actions: []string{"create"},
			}},
			OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{{
				Name:    "namespace",
				Actions: []string{"create"},
			}},
		}),
		ProvisionApply: []*sdkproto.Response{{
			Type: &sdkproto.Response_Apply{Apply: &sdkproto.ApplyComplete{
				State: []byte(state),
				FoundationOutputs: []*sdkproto.FoundationOutput{{
					Name:  "namespace",
					Value: []byte(`"shared"`),
					Type:  []byte(`"string"`),
				}},
			}},
		}},
	}
}

// createEchoFoundation creates a foundation whose first version runs the
// given echo responses on the foundation daemons.
func (e foundationsCLITestEnv) createEchoFoundation(t *testing.T, responses *echo.Responses) codersdk.Foundation {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	archive, err := echo.Tar(responses)
	require.NoError(t, err)
	upload, err := e.client.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(archive))
	require.NoError(t, err)
	foundation, err := e.exp.CreateFoundation(ctx, e.owner.OrganizationID, codersdk.CreateFoundationRequest{
		Name:            testutil.GetRandomNameHyphenated(t),
		ProvisionerTags: foundationBuildTags,
		FileID:          upload.ID,
	})
	require.NoError(t, err)
	return foundation
}

// buildFoundation runs a build of the foundation through the API and
// requires it to succeed.
func (e foundationsCLITestEnv) buildFoundation(t *testing.T, foundationID uuid.UUID, action codersdk.FoundationBuildAction) codersdk.FoundationBuild {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	build, err := e.exp.CreateFoundationBuild(ctx, foundationID, codersdk.CreateFoundationBuildRequest{Action: action})
	require.NoError(t, err)
	var finished codersdk.FoundationBuild
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		finished, err = e.exp.FoundationBuild(ctx, foundationID, build.ID)
		if !assert.NoError(t, err) {
			return false
		}
		return finished.Job.CompletedAt != nil
	}, testutil.IntervalFast)
	require.Equal(t, codersdk.ProvisionerJobSucceeded, finished.Job.Status, finished.Job.Error)
	return finished
}

func (e foundationsCLITestEnv) requireFoundationDeleted(t *testing.T, foundationID uuid.UUID) {
	t.Helper()
	_, err := e.exp.Foundation(testutil.Context(t, testutil.WaitLong), foundationID)
	var sdkErr *codersdk.Error
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, http.StatusNotFound, sdkErr.StatusCode())
}

func TestExpFoundationsBuilds(t *testing.T) {
	t.Parallel()

	env := newFoundationBuildsCLITestEnv(t)

	t.Run("PlanThenApplyPlan", func(t *testing.T) {
		t.Parallel()
		responses := foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1))
		responses.ProvisionPlan = foundationPlanResponses(&sdkproto.FoundationPlanSummary{
			ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
				{Address: "kubernetes_namespace.shared", Actions: []string{"create"}},
				{Address: "kubernetes_config_map.settings", Actions: []string{"update"}},
				{Address: "kubernetes_secret.token", Actions: []string{"delete", "create"}},
				{Address: "kubernetes_role.legacy", Actions: []string{"delete"}},
			},
			OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
				{Name: "endpoint", Actions: []string{"update"}, AfterUnknown: true},
				{Name: "namespace", Actions: []string{"create"}},
				{Name: "token", Actions: []string{"no-op"}, Sensitive: true},
			},
		})
		f := env.createEchoFoundation(t, responses)

		stdout, _, err := env.runFoundations(t, "plan", f.Name)
		require.NoError(t, err)
		builds, err := env.exp.FoundationBuilds(testutil.Context(t, testutil.WaitLong), f.ID, codersdk.Pagination{})
		require.NoError(t, err)
		require.Len(t, builds, 1)
		plan := builds[0]
		require.Equal(t, codersdk.FoundationBuildActionPlan, plan.Action)

		require.Contains(t, stdout, "Planning Infrastructure", "the Plan's logs are streamed")
		require.Contains(t, stdout, "Plan build #1 of version")
		require.Contains(t, stdout, plan.ID.String())
		require.Contains(t, stdout, "Resources: 1 to create, 1 to update, 1 to replace, 1 to delete.")
		require.Contains(t, stdout, "+   kubernetes_namespace.shared")
		require.Contains(t, stdout, "~   kubernetes_config_map.settings")
		require.Contains(t, stdout, "-/+ kubernetes_secret.token")
		require.Contains(t, stdout, "-   kubernetes_role.legacy")
		require.Contains(t, stdout, "Outputs: 2 changed, 1 unchanged.")
		require.Contains(t, stdout, "endpoint (update, known after apply)")
		require.Contains(t, stdout, "Outputs known only after the Apply:\n  endpoint")
		require.Contains(t, stdout, "coder exp foundations apply "+f.Name+" --plan 1")

		stdout, _, err = env.runFoundations(t, "apply", f.Name, "--plan", "1", "--yes")
		require.NoError(t, err)
		require.Contains(t, stdout, "Changes from Plan build #1")
		require.Contains(t, stdout, "The Apply deletes or replaces these resources")
		require.Contains(t, stdout, "kubernetes_secret.token (replace)")
		require.Contains(t, stdout, "kubernetes_role.legacy (delete)")
		require.Contains(t, stdout, "was applied with version")
		got := env.foundation(t, f.ID)
		require.Equal(t, codersdk.FoundationStatusApplied, got.Status)
		require.Len(t, got.Outputs, 1)

		// The Plan ran against no state, so it is stale now.
		_, _, err = env.runFoundations(t, "apply", f.Name, "--plan", plan.ID.String(), "--yes")
		require.ErrorContains(t, err, "plan build #1 is stale")
		_, _, err = env.runFoundations(t, "apply", f.Name, "--plan", "2", "--yes")
		require.ErrorContains(t, err, "is not a Plan: its action is apply")
		_, _, err = env.runFoundations(t, "apply", f.Name, "--plan", "latest", "--yes")
		require.ErrorContains(t, err, `invalid build "latest"`)
	})

	t.Run("PlanFails", func(t *testing.T) {
		t.Parallel()
		responses := foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1))
		responses.ProvisionPlan = []*sdkproto.Response{{
			Type: &sdkproto.Response_Plan{Plan: &sdkproto.PlanComplete{Error: "invalid provider configuration"}},
		}}
		f := env.createEchoFoundation(t, responses)

		_, _, err := env.runFoundations(t, "plan", f.Name)
		require.ErrorContains(t, err, "plan build #1 of foundation")
		require.ErrorContains(t, err, "invalid provider configuration")
	})

	t.Run("ApplyPrompts", func(t *testing.T) {
		t.Parallel()
		f := env.createEchoFoundation(t, foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1)))

		for _, answer := range []string{"no", "yes"} {
			ctx := testutil.Context(t, testutil.WaitLong)
			inv, root := clitest.New(t, "exp", "foundations", "apply", f.Name)
			clitest.SetupConfig(t, env.client, root)
			stdout := expecter.NewAttachedToInvocation(t, inv)
			stdin := testutil.NewWriterAttachedToInvocation(t, testutil.Logger(t).Named("stdin"), inv)
			done := make(chan error, 1)
			go func() {
				done <- inv.WithContext(ctx).Run()
			}()

			stdout.ExpectMatch(ctx, "Changes are unknown")
			stdout.ExpectMatch(ctx, "Apply version")
			stdin.WriteLine(answer)
			if answer == "no" {
				require.Error(t, testutil.TryReceive(ctx, t, done))
				env.requireNoFoundationBuilds(t, f.ID)
				continue
			}
			stdout.ExpectMatch(ctx, "was applied with version")
			require.NoError(t, testutil.TryReceive(ctx, t, done))
		}
		require.Equal(t, codersdk.FoundationStatusApplied, env.foundation(t, f.ID).Status)
	})

	t.Run("ApplyShowsTemplatesLosingCoverage", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createEchoFoundation(t, foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1)))
		kept := env.template(t)
		dropped := env.template(t)
		for _, template := range []codersdk.Template{kept, dropped} {
			_, err := env.exp.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: f.ID})
			require.NoError(t, err)
		}
		env.buildFoundation(t, f.ID, codersdk.FoundationBuildActionApply)
		_, err := env.exp.DeleteTemplateFoundation(ctx, dropped.ID)
		require.NoError(t, err)
		// A workspace keeps the attached template in the dependents.
		dbgen.Workspace(t, env.db, database.WorkspaceTable{
			OwnerID:        env.owner.UserID,
			OrganizationID: env.owner.OrganizationID,
			TemplateID:     kept.ID,
		})

		stdout, _, err := env.runFoundations(t, "apply", f.Name, "--yes")
		require.NoError(t, err)
		require.Contains(t, stdout, "These templates lose coverage")
		require.Contains(t, stdout, dropped.Name+" (0 running, 0 stopped, 0 other workspaces)")
		require.Contains(t, stdout, kept.Name)
		require.Contains(t, stdout, "Pass --allow-destructive")

		attached := env.foundation(t, f.ID).Templates
		require.Len(t, attached, 1, "the Apply drops the detached template")
		require.Equal(t, kept.ID, attached[0].ID)
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createEchoFoundation(t, foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1)))
		env.buildFoundation(t, f.ID, codersdk.FoundationBuildActionApply)
		template := env.template(t)
		_, err := env.exp.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: f.ID})
		require.NoError(t, err)
		dbgen.Workspace(t, env.db, database.WorkspaceTable{
			OwnerID:        env.owner.UserID,
			OrganizationID: env.owner.OrganizationID,
			TemplateID:     template.ID,
		})

		stdout, _, err := env.runFoundations(t, "destroy", f.Name, "--yes")
		require.ErrorContains(t, err, "destroy protection is on and workspaces depend on foundation "+fmt.Sprintf("%q (1)", f.Name))
		require.ErrorContains(t, err, "--prevent-destroy-with-workspaces=false")
		require.Contains(t, stdout, template.Name)
		builds, err := env.exp.FoundationBuilds(ctx, f.ID, codersdk.Pagination{})
		require.NoError(t, err)
		require.Len(t, builds, 1, "no Destroy was started")

		preventDestroy := false
		_, err = env.exp.UpdateFoundation(ctx, f.ID, codersdk.UpdateFoundationRequest{PreventDestroyWithWorkspaces: &preventDestroy})
		require.NoError(t, err)
		stdout, _, err = env.runFoundations(t, "destroy", f.Name, "--yes")
		require.NoError(t, err)
		require.Contains(t, stdout, "was destroyed in build #2")
		got := env.foundation(t, f.ID)
		require.Equal(t, codersdk.FoundationStatusDestroyed, got.Status)
		require.Empty(t, got.Outputs)
	})

	t.Run("DeleteWithoutState", func(t *testing.T) {
		t.Parallel()
		f := env.createEchoFoundation(t, foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1)))

		stdout, _, err := env.runFoundations(t, "delete", f.Name, "--yes")
		require.NoError(t, err)
		require.Contains(t, stdout, "Foundation "+f.Name+" was deleted.")
		require.NotContains(t, stdout, "still has infrastructure")
		env.requireFoundationDeleted(t, f.ID)
	})

	t.Run("DeleteWithState", func(t *testing.T) {
		t.Parallel()
		f := env.createEchoFoundation(t, foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1)))
		env.buildFoundation(t, f.ID, codersdk.FoundationBuildActionApply)

		stdout, _, err := env.runFoundations(t, "delete", f.Name, "--yes")
		require.NoError(t, err)
		require.Contains(t, stdout, "still has infrastructure")
		require.Contains(t, stdout, "Destroying in build #2")
		require.Contains(t, stdout, "was destroyed in build #2 and deleted.")
		env.requireFoundationDeleted(t, f.ID)
	})

	t.Run("Builds", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createEchoFoundation(t, foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1)))
		_, _, err := env.runFoundations(t, "builds", f.Name)
		require.NoError(t, err)

		env.buildFoundation(t, f.ID, codersdk.FoundationBuildActionPlan)
		apply := env.buildFoundation(t, f.ID, codersdk.FoundationBuildActionApply)
		version, err := env.exp.FoundationVersion(ctx, f.ID, apply.FoundationVersionID)
		require.NoError(t, err)
		owner, err := env.client.User(ctx, codersdk.Me)
		require.NoError(t, err)

		stdout, _, err := env.runFoundations(t, "builds", f.Name)
		require.NoError(t, err)
		for _, header := range []string{"BUILD", "ACTION", "STATUS", "DISPOSITION", "VERSION", "INITIATOR", "CREATED AT"} {
			require.Contains(t, stdout, header)
		}
		require.Contains(t, stdout, "plan")
		require.Contains(t, stdout, "apply")
		require.Contains(t, stdout, "succeeded")
		require.Contains(t, stdout, "checkpoint")
		require.Contains(t, stdout, version.Name)
		require.Contains(t, stdout, owner.Username)

		stdout, _, err = env.runFoundations(t, "builds", f.Name, "-o", "json")
		require.NoError(t, err)
		var builds []codersdk.FoundationBuild
		require.NoError(t, json.Unmarshal([]byte(stdout), &builds))
		require.Len(t, builds, 2)
		require.Equal(t, apply.ID, builds[0].ID, "builds are listed newest first")
		require.Equal(t, codersdk.FoundationBuildActionPlan, builds[1].Action)

		stdout, _, err = env.runFoundations(t, "builds", f.Name, "--limit", "1", "-o", "json")
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal([]byte(stdout), &builds))
		require.Len(t, builds, 1)
		require.Equal(t, apply.ID, builds[0].ID)
	})

	t.Run("StatePull", func(t *testing.T) {
		t.Parallel()
		lineage := uuid.NewString()
		f := env.createEchoFoundation(t, foundationEchoResponses(foundationTerraformState(lineage, 1)))

		_, _, err := env.runFoundations(t, "state", "pull", f.Name)
		require.ErrorContains(t, err, "has no Terraform state")

		apply := env.buildFoundation(t, f.ID, codersdk.FoundationBuildActionApply)
		file := filepath.Join(t.TempDir(), "foundation.tfstate")
		_, stderr, err := env.runFoundations(t, "state", "pull", f.Name, file)
		require.NoError(t, err)
		require.Contains(t, stderr, "Wrote the state of build #1")
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.JSONEq(t, foundationTerraformState(lineage, 1), string(data))

		stdout, _, err := env.runFoundations(t, "state", "pull", f.Name, "--build", apply.ID.String())
		require.NoError(t, err)
		require.JSONEq(t, foundationTerraformState(lineage, 1), stdout)
	})

	t.Run("Reconcile", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		lineage := uuid.NewString()
		responses := foundationEchoResponses(foundationTerraformState(lineage, 1))
		// Without authoritative state, the outcome of the Apply is unknown.
		responses.ProvisionApply = []*sdkproto.Response{{
			Type: &sdkproto.Response_Apply{Apply: &sdkproto.ApplyComplete{
				Error: "lost the connection to the cluster",
			}},
		}}
		f := env.createEchoFoundation(t, responses)

		_, _, err := env.runFoundations(t, "reconcile", f.Name, "--yes")
		require.ErrorContains(t, err, "does not need reconciliation")

		stdout, _, err := env.runFoundations(t, "apply", f.Name, "--yes")
		require.ErrorContains(t, err, "lost the connection to the cluster")
		require.Contains(t, stdout, "State disposition: unknown.")
		require.Contains(t, stdout, "Foundation status: needs_reconciliation")
		require.Contains(t, stdout, "coder exp foundations reconcile "+f.Name)
		require.Equal(t, codersdk.FoundationStatusNeedsReconciliation, env.foundation(t, f.ID).Status)
		builds, err := env.exp.FoundationBuilds(ctx, f.ID, codersdk.Pagination{})
		require.NoError(t, err)
		require.Len(t, builds, 1)
		interrupted := builds[0]

		_, _, err = env.runFoundations(t, "apply", f.Name, "--yes")
		require.ErrorContains(t, err, "needs reconciliation")
		_, _, err = env.runFoundations(t, "destroy", f.Name, "--yes")
		require.ErrorContains(t, err, "needs reconciliation")

		state := foundationTerraformState(lineage, 2)
		file := filepath.Join(t.TempDir(), "foundation.tfstate")
		require.NoError(t, os.WriteFile(file, []byte(state), 0o600))
		stdout, _, err = env.runFoundations(t, "reconcile", f.Name, "--state", file, "--yes")
		require.NoError(t, err)
		require.Contains(t, stdout, "replaces the foundation's state with the state in "+file)
		require.Contains(t, stdout, "Status: failed.")

		got := env.foundation(t, f.ID)
		require.Equal(t, codersdk.FoundationStatusFailed, got.Status)
		require.Equal(t, &interrupted.ID, got.StateBuildID, "the uploaded state is stored on the interrupted build")
		stored, err := env.exp.FoundationBuildState(ctx, f.ID, interrupted.ID)
		require.NoError(t, err)
		require.JSONEq(t, state, string(stored))
	})

	t.Run("UseCurrentFoundationSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createEchoFoundation(t, foundationEchoResponses(foundationTerraformState(uuid.NewString(), 1)))
		env.buildFoundation(t, f.ID, codersdk.FoundationBuildActionApply)
		template := env.template(t)
		_, err := env.exp.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: f.ID})
		require.NoError(t, err)
		workspace := coderdtest.CreateWorkspace(t, env.client, template.ID)
		start := coderdtest.AwaitWorkspaceBuildJobCompleted(t, env.client, workspace.LatestBuild.ID)
		require.NotNil(t, start.Foundation)
		require.Equal(t, *env.foundation(t, f.ID).OutputSnapshotID, start.Foundation.SnapshotID)

		// Each Apply publishes a snapshot newer than the one the workspace's
		// state is paired with, which a stop or delete uses by default.
		for _, args := range [][]string{
			{"stop", workspace.Name, "--use-current-foundation-snapshot", "--yes"},
			{"delete", workspace.Name, "--use-current-foundation-snapshot", "--yes"},
		} {
			env.buildFoundation(t, f.ID, codersdk.FoundationBuildActionApply)
			current := env.foundation(t, f.ID).OutputSnapshotID
			require.NotNil(t, current)

			_, _, err := env.run(t, args...)
			require.NoError(t, err, "args: %v", args)
			got, err := env.client.WorkspaceByOwnerAndName(ctx, codersdk.Me, workspace.Name, codersdk.WorkspaceOptions{IncludeDeleted: true})
			require.NoError(t, err)
			require.Equal(t, codersdk.WorkspaceTransition(args[0]), got.LatestBuild.Transition)
			require.NotNil(t, got.LatestBuild.Foundation, "args: %v", args)
			require.Equal(t, *current, got.LatestBuild.Foundation.SnapshotID, "args: %v", args)
		}
	})
}
