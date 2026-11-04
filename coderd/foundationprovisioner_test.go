package coderd_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionerd"
	provisionerdproto "github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// TestFoundationBuildOnProvisioner runs foundation builds end to end on a
// provisioner daemon, with the echo provisioner standing in for Terraform: a
// Plan is reviewed, the Apply of that Plan publishes an output snapshot, and
// a workspace start pins it.
func TestFoundationBuildOnProvisioner(t *testing.T) {
	t.Parallel()

	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		IncludeProvisionerDaemon: true,
		DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
			dv.Experiments = []string{string(codersdk.ExperimentFoundations)}
		}),
	})
	owner := coderdtest.CreateFirstUser(t, client)
	expClient := codersdk.NewExperimentalClient(client)
	tags := map[string]string{"pool": "foundations"}
	startFoundationProvisionerDaemon(t, api, tags)

	ctx := testutil.Context(t, testutil.WaitLong)

	state := terraformState(uuid.NewString(), 1)
	archive, err := echo.Tar(&echo.Responses{
		ProvisionPlan: []*sdkproto.Response{{
			Type: &sdkproto.Response_Plan{Plan: &sdkproto.PlanComplete{
				FoundationPlanSummary: &sdkproto.FoundationPlanSummary{
					ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{{
						Address: "kubernetes_namespace.shared",
						Actions: []string{"create"},
					}},
					OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{{
						Name:    "namespace",
						Actions: []string{"create"},
					}},
				},
			}},
		}},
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
	})
	require.NoError(t, err)
	file, err := client.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(archive))
	require.NoError(t, err)
	f, err := expClient.CreateFoundation(ctx, owner.OrganizationID, codersdk.CreateFoundationRequest{
		Name:            testutil.GetRandomNameHyphenated(t),
		ProvisionerTags: tags,
		FileID:          file.ID,
	})
	require.NoError(t, err)

	plan, err := expClient.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
		Action: codersdk.FoundationBuildActionPlan,
	})
	require.NoError(t, err)
	plan = awaitFoundationBuild(ctx, t, expClient, f.ID, plan.ID)
	require.Equal(t, codersdk.ProvisionerJobSucceeded, plan.Job.Status, plan.Job.Error)
	require.NotNil(t, plan.PlanSummary)
	assert.Equal(t, []codersdk.FoundationResourceChange{{
		Address: "kubernetes_namespace.shared",
		Actions: []string{"create"},
	}}, plan.PlanSummary.ResourceChanges)

	// The Apply re-plans and the provisioner compares the fresh plan with
	// the reviewed one before applying.
	apply, err := expClient.CreateFoundationBuild(ctx, f.ID, codersdk.CreateFoundationBuildRequest{
		Action:      codersdk.FoundationBuildActionApply,
		PlanBuildID: plan.ID,
	})
	require.NoError(t, err)
	apply = awaitFoundationBuild(ctx, t, expClient, f.ID, apply.ID)
	require.Equal(t, codersdk.ProvisionerJobSucceeded, apply.Job.Status, apply.Job.Error)
	require.NotNil(t, apply.StateDisposition)
	assert.Equal(t, codersdk.FoundationStateDispositionCheckpoint, *apply.StateDisposition)

	f, err = expClient.Foundation(ctx, f.ID)
	require.NoError(t, err)
	require.Equal(t, codersdk.FoundationStatusApplied, f.Status)
	require.Nil(t, f.ActiveBuildID, "the Apply releases the build fence")
	require.NotNil(t, f.OutputSnapshotID, "the Apply publishes an output snapshot")
	require.Len(t, f.Outputs, 1)
	assert.Equal(t, "namespace", f.Outputs[0].Name)
	assert.JSONEq(t, `"shared"`, string(f.Outputs[0].Value))

	// The foundation's state is the state Terraform returned.
	gotState, err := expClient.FoundationBuildState(ctx, f.ID, apply.ID)
	require.NoError(t, err)
	assert.JSONEq(t, state, string(gotState))

	// A workspace start pins the published snapshot.
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID, func(req *codersdk.CreateTemplateRequest) {
		req.FoundationID = &f.ID
	})
	workspace := coderdtest.CreateWorkspace(t, client, template.ID)
	build := coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)
	require.Equal(t, codersdk.ProvisionerJobSucceeded, build.Job.Status, build.Job.Error)
	require.NotNil(t, build.Foundation, "the workspace build should pin the foundation's snapshot")
	assert.Equal(t, f.ID, build.Foundation.ID)
	assert.Equal(t, *f.OutputSnapshotID, build.Foundation.SnapshotID)
}

// startFoundationProvisionerDaemon starts an in-memory provisioner daemon
// that takes Terraform jobs with the given tags and runs them on the echo
// provisioner, since foundation builds always use the Terraform provisioner.
func startFoundationProvisionerDaemon(t *testing.T, api *coderd.API, tags map[string]string) {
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
			Logger:        testutil.Logger(t).Named("echo"),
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
		return api.CreateInMemoryTaggedProvisionerDaemon(dialCtx, "foundations", []codersdk.ProvisionerType{codersdk.ProvisionerTypeTerraform}, tags)
	}, &provisionerd.Options{
		Logger:         testutil.Logger(t).Named("provisionerd"),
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

// awaitFoundationBuild waits for a foundation build's job to finish.
func awaitFoundationBuild(ctx context.Context, t *testing.T, client *codersdk.ExperimentalClient, foundationID, buildID uuid.UUID) codersdk.FoundationBuild {
	t.Helper()
	var build codersdk.FoundationBuild
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		var err error
		build, err = client.FoundationBuild(ctx, foundationID, buildID)
		if !assert.NoError(t, err) {
			return false
		}
		return build.Job.CompletedAt != nil
	}, testutil.IntervalFast)
	return build
}
