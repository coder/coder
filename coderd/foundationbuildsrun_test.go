package coderd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionerd"
	provisionerdproto "github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// foundationRun is a deployment with the foundations experiment on, and a
// foundation whose builds the echo provisioner runs.
type foundationRun struct {
	api   *coderd.API
	orgID uuid.UUID
	// admin is a template admin of the organization.
	admin      *codersdk.ExperimentalClient
	foundation database.Foundation
}

// foundationRunOptions are the parts of a foundationRun that differ between
// the tests.
type foundationRunOptions struct {
	// jobTypes are the job types that the built-in provisioner daemons of
	// the deployment accept. With none they accept the default ones.
	jobTypes []codersdk.ProvisionerJobType
	// noDaemon leaves the deployment without a provisioner daemon.
	noDaemon bool
	// responses are what the echo provisioner answers in a build of the
	// foundation.
	responses *echo.Responses
}

// withFoundationBuilds are the job types of a daemon that also accepts
// foundation builds.
func withFoundationBuilds() []codersdk.ProvisionerJobType {
	return append(codersdk.DefaultProvisionerDaemonJobTypes(), codersdk.ProvisionerJobTypeFoundationBuild)
}

func newFoundationRun(t *testing.T, options foundationRunOptions) *foundationRun {
	t.Helper()

	db, ps := dbtestutil.NewDB(t)
	ownerClient, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   ps,
		IncludeProvisionerDaemon: !options.noDaemon,
		DeploymentValues: coderdtest.DeploymentValues(t, func(v *codersdk.DeploymentValues) {
			v.Experiments = []string{string(codersdk.ExperimentFoundations)}
			if len(options.jobTypes) > 0 {
				v.Provisioner.DaemonJobTypes = slice.ToStrings(options.jobTypes)
			}
		}),
	})
	owner := coderdtest.CreateFirstUser(t, ownerClient)
	admin, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))

	// The routes create a foundation for Terraform. This one is for the
	// echo provisioner, and its version holds the echo responses.
	foundation := dbgen.Foundation(t, db, database.Foundation{
		OrganizationID: owner.OrganizationID,
		CreatedBy:      owner.UserID,
		Provisioner:    database.ProvisionerTypeEcho,
	})
	files, err := echo.Tar(options.responses)
	require.NoError(t, err)
	file := dbgen.File(t, db, database.File{CreatedBy: owner.UserID, Hash: uuid.NewString(), Data: files})
	dbgen.FoundationVersion(t, db, database.FoundationVersion{
		FoundationID: foundation.ID,
		FileID:       file.ID,
		CreatedBy:    owner.UserID,
	})

	return &foundationRun{
		api:        api,
		orgID:      owner.OrganizationID,
		admin:      codersdk.NewExperimentalClient(admin),
		foundation: foundation,
	}
}

// plan starts a Plan of the foundation's version.
func (r *foundationRun) plan(ctx context.Context, t *testing.T) codersdk.FoundationBuild {
	t.Helper()
	build, err := r.admin.CreateFoundationPlan(ctx, r.orgID, r.foundation.Name, codersdk.CreateFoundationPlanRequest{})
	require.NoError(t, err)
	return build
}

// apply starts an Apply of the Plan.
func (r *foundationRun) apply(ctx context.Context, t *testing.T, planID uuid.UUID) codersdk.FoundationBuild {
	t.Helper()
	build, err := r.admin.CreateFoundationApply(ctx, r.orgID, r.foundation.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: planID})
	require.NoError(t, err)
	return build
}

// build reads a build of the foundation.
func (r *foundationRun) build(ctx context.Context, t *testing.T, buildID uuid.UUID) codersdk.FoundationBuild {
	t.Helper()
	build, err := r.admin.FoundationBuild(ctx, r.orgID, r.foundation.Name, buildID.String())
	require.NoError(t, err)
	return build
}

// succeeded waits for the job of the build to complete, requires that it
// succeeded, and returns the build as it reads then.
func (r *foundationRun) succeeded(ctx context.Context, t *testing.T, buildID uuid.UUID) codersdk.FoundationBuild {
	t.Helper()
	var build codersdk.FoundationBuild
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		var err error
		build, err = r.admin.FoundationBuild(ctx, r.orgID, r.foundation.Name, buildID.String())
		return assert.NoError(t, err) && build.Job.CompletedAt != nil
	}, testutil.IntervalFast)
	require.Equal(t, codersdk.ProvisionerJobSucceeded, build.Job.Status, build.Job.Error)
	return build
}

// foundationResponses are the answers of the echo provisioner to a Plan and
// to an Apply of a foundation. The Apply answers with the state.
func foundationResponses(state []byte) *echo.Responses {
	return &echo.Responses{
		Parse:         echo.ParseComplete,
		ProvisionInit: echo.InitComplete,
		ProvisionPlan: []*sdkproto.Response{{Type: &sdkproto.Response_Plan{Plan: &sdkproto.PlanComplete{
			FoundationPlanFile: []byte("plan file"),
			FoundationPlanDiff: "the rendering",
			FoundationPlanSummary: &sdkproto.FoundationPlanSummary{
				ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
					{Address: "terraform_data.network", Actions: []string{"create"}},
				},
				OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
					{Name: "region", Actions: []string{"create"}},
					{Name: "token", Actions: []string{"create"}, Sensitive: true},
				},
			},
		}}}},
		ProvisionApply: []*sdkproto.Response{{Type: &sdkproto.Response_Apply{Apply: &sdkproto.ApplyComplete{
			State: state,
			FoundationOutputs: []*sdkproto.FoundationOutput{
				{Name: "region", Type: []byte(`"string"`), Value: []byte(`"eu-north-1"`)},
				{Name: "token", Type: []byte(`"string"`), Value: []byte(`"secret-token"`), Sensitive: true},
			},
		}}}},
	}
}

// foundationState is a Terraform state file with one resource, padded to at
// least size bytes.
func foundationState(t *testing.T, size int) []byte {
	t.Helper()
	state, err := json.Marshal(map[string]any{
		"version": 4,
		"serial":  1,
		"lineage": "5f0d9c1e-6a3b-4c27-9e52-0f1b7c3d8a44",
		"resources": []map[string]any{
			{"mode": "managed", "type": "terraform_data", "name": "network", "padding": strings.Repeat("x", size)},
		},
	})
	require.NoError(t, err)
	return state
}

// A foundation build runs from the request to its stored result: a built-in
// provisioner daemon that accepts foundation builds runs the Plan and the
// Apply.
func TestFoundationBuildsRun(t *testing.T) {
	t.Parallel()

	state := foundationState(t, 0)
	run := newFoundationRun(t, foundationRunOptions{
		jobTypes:  withFoundationBuilds(),
		responses: foundationResponses(state),
	})
	ctx := testutil.Context(t, testutil.WaitLong)

	plan := run.succeeded(ctx, t, run.plan(ctx, t).ID)
	require.Equal(t, "the rendering", plan.PlanDiff)
	require.Equal(t, &codersdk.FoundationPlanSummary{
		ResourceChanges: []codersdk.FoundationResourceChange{
			{Address: "terraform_data.network", Actions: []string{"create"}},
		},
		OutputChanges: []codersdk.FoundationOutputChange{
			{Name: "region", Actions: []string{"create"}},
			{Name: "token", Actions: []string{"create"}, Sensitive: true},
		},
	}, plan.PlanSummary)
	require.NotNil(t, plan.PlanReview)
	require.True(t, plan.PlanReview.CanApply, plan.PlanReview.BlockedReason)

	apply := run.succeeded(ctx, t, run.apply(ctx, t, plan.ID).ID)

	foundation, err := run.admin.Foundation(ctx, run.orgID, run.foundation.Name)
	require.NoError(t, err)
	require.Equal(t, codersdk.FoundationStatusApplied, foundation.Status)
	require.Equal(t, &apply.ID, foundation.AppliedBuildID)
	require.Equal(t, &apply.ID, foundation.StateBuildID)
	// The value of the sensitive output is left out.
	require.Equal(t, []codersdk.FoundationOutput{
		{Name: "region", Type: json.RawMessage(`"string"`), Value: json.RawMessage(`"eu-north-1"`)},
		{Name: "token", Type: json.RawMessage(`"string"`), Sensitive: true},
	}, foundation.Outputs)
	stored, stateBuildID, err := run.admin.FoundationState(ctx, run.orgID, run.foundation.Name)
	require.NoError(t, err)
	require.Equal(t, apply.ID, stateBuildID)
	require.Equal(t, state, stored)

	// The Plan that the Apply ran is stale.
	plan = run.build(ctx, t, plan.ID)
	require.NotNil(t, plan.PlanReview)
	require.False(t, plan.PlanReview.CanApply)
	require.Equal(t, codersdk.FoundationPlanBlockedReasonStale, plan.PlanReview.BlockedReason)
}

// resultAnswers are coderd's answers to the results that a provisioner
// daemon sent, by job.
type resultAnswers struct {
	mu sync.Mutex // Protects following.
	// lose is the number of jobs whose first result is still to be answered
	// with a lost answer.
	lose    int
	answers map[uuid.UUID][]error
}

// record keeps coderd's answer to a result of the job, and reports whether
// the daemon is not to get it.
func (a *resultAnswers) record(jobID string, answer error) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := uuid.MustParse(jobID)
	a.answers[id] = append(a.answers[id], answer)
	if len(a.answers[id]) > 1 || a.lose == 0 {
		return false
	}
	a.lose--
	return true
}

// of returns coderd's answers to the results of the job, in their order.
func (a *resultAnswers) of(jobID uuid.UUID) []error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]error{}, a.answers[jobID]...)
}

// lossyDaemonClient is the connection of a provisioner daemon to coderd on
// which answers to results are lost: coderd gets the result and answers it,
// and the daemon gets an error.
type lossyDaemonClient struct {
	provisionerdproto.DRPCProvisionerDaemonClient
	results *resultAnswers
}

func (c lossyDaemonClient) CompleteJob(ctx context.Context, completed *provisionerdproto.CompletedJob) (*provisionerdproto.Empty, error) {
	answer, err := c.DRPCProvisionerDaemonClient.CompleteJob(ctx, completed)
	if c.results.record(completed.GetJobId(), err) {
		return nil, xerrors.New("the answer is lost")
	}
	return answer, err
}

// newLossyDaemon starts a built-in provisioner daemon with the echo
// provisioner. The answer to the first result of each of its first lose
// jobs is lost.
func newLossyDaemon(t *testing.T, api *coderd.API, lose int) *resultAnswers {
	t.Helper()

	workDir := t.TempDir()
	echoClient, echoServer := drpcsdk.ProvisionerMemTransportPipe()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		err := echo.Serve(ctx, &provisionersdk.ServeOptions{
			Listener:      echoServer,
			WorkDirectory: workDir,
			Logger:        api.Logger.Named("echo").Leveled(slog.LevelDebug),
		})
		assert.NoError(t, err)
	}()
	testutil.Cleanup(t, func() {
		_ = echoClient.Close()
		_ = echoServer.Close()
		cancel()
		<-served
	})

	results := &resultAnswers{lose: lose, answers: map[uuid.UUID][]error{}}
	connected := make(chan struct{})
	daemon := provisionerd.New(func(dialCtx context.Context) (provisionerdproto.DRPCProvisionerDaemonClient, error) {
		client, err := api.CreateInMemoryTaggedProvisionerDaemon(dialCtx, "lossy", []codersdk.ProvisionerType{codersdk.ProvisionerTypeEcho}, nil)
		if err != nil {
			return nil, err
		}
		return lossyDaemonClient{DRPCProvisionerDaemonClient: client, results: results}, nil
	}, &provisionerd.Options{
		Logger:              api.Logger.Named("provisionerd").Leveled(slog.LevelDebug),
		UpdateInterval:      250 * time.Millisecond,
		ForceCancelInterval: 5 * time.Second,
		Connector: provisionerd.LocalProvisioners{
			string(database.ProvisionerTypeEcho): sdkproto.NewDRPCProvisionerClient(echoClient),
		},
		InitConnectionCh: connected,
	})
	closer := coderdtest.NewProvisionerDaemonCloser(daemon)
	testutil.Cleanup(t, func() {
		_ = closer.Close()
	})
	testutil.TryReceive(testutil.Context(t, testutil.WaitLong), t, connected)
	return results
}

// coderd stores the result of a Plan and of an Apply, and neither answer
// reaches the daemon. The daemon sends each result again, coderd answers as
// for a result that it stored, and the daemon takes the next job.
func TestFoundationBuildsRun_LostAnswer(t *testing.T) {
	t.Parallel()

	state := foundationState(t, 0)
	run := newFoundationRun(t, foundationRunOptions{
		jobTypes:  withFoundationBuilds(),
		noDaemon:  true,
		responses: foundationResponses(state),
	})
	results := newLossyDaemon(t, run.api, 2)
	ctx := testutil.Context(t, testutil.WaitLong)

	plan := run.succeeded(ctx, t, run.plan(ctx, t).ID)

	// The daemon takes the Apply when it has an answer to the Plan's result.
	apply := run.succeeded(ctx, t, run.apply(ctx, t, plan.ID).ID)
	require.Equal(t, []error{nil, nil}, results.of(plan.Job.ID))
	plan = run.build(ctx, t, plan.ID)
	require.Equal(t, codersdk.ProvisionerJobSucceeded, plan.Job.Status)
	require.Equal(t, "the rendering", plan.PlanDiff)

	// The daemon takes the next Plan when it has an answer to the Apply's
	// result.
	next := run.succeeded(ctx, t, run.plan(ctx, t).ID)
	require.Equal(t, []error{nil, nil}, results.of(apply.Job.ID))
	require.Equal(t, []error{nil}, results.of(next.Job.ID))
	foundation, err := run.admin.Foundation(ctx, run.orgID, run.foundation.Name)
	require.NoError(t, err)
	require.Equal(t, codersdk.FoundationStatusApplied, foundation.Status)
	require.Equal(t, &apply.ID, foundation.StateBuildID)
	stored, _, err := run.admin.FoundationState(ctx, run.orgID, run.foundation.Name)
	require.NoError(t, err)
	require.Equal(t, state, stored)
}

// A foundation job with a state of more than 4 MiB reaches the daemon, and
// a result with such a state reaches coderd.
func TestFoundationBuildsRun_LargeState(t *testing.T) {
	t.Parallel()

	state := foundationState(t, 5<<20)
	run := newFoundationRun(t, foundationRunOptions{
		jobTypes:  withFoundationBuilds(),
		responses: foundationResponses(state),
	})
	ctx := testutil.Context(t, testutil.WaitLong)

	plan := run.succeeded(ctx, t, run.plan(ctx, t).ID)

	// The result of the Apply holds the state.
	run.succeeded(ctx, t, run.apply(ctx, t, plan.ID).ID)
	stored, _, err := run.admin.FoundationState(ctx, run.orgID, run.foundation.Name)
	require.NoError(t, err)
	require.True(t, bytes.Equal(state, stored), "stored %d bytes of a state of %d", len(stored), len(state))

	// The job of the next Plan holds the state.
	run.succeeded(ctx, t, run.plan(ctx, t).ID)
}

// A provisioner daemon that does not accept foundation builds is handed
// none: the build stays queued while the daemon runs a job that was queued
// after it.
func TestFoundationBuildsRun_DaemonWithoutJobType(t *testing.T) {
	t.Parallel()

	run := newFoundationRun(t, foundationRunOptions{
		responses: foundationResponses(foundationState(t, 0)),
	})
	ctx := testutil.Context(t, testutil.WaitLong)

	plan := run.plan(ctx, t)

	version := coderdtest.CreateTemplateVersion(t, run.admin.Client, run.orgID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, run.admin.Client, version.ID)

	plan = run.build(ctx, t, plan.ID)
	require.Equal(t, codersdk.ProvisionerJobPending, plan.Job.Status)
	require.Nil(t, plan.Job.WorkerID)
}
