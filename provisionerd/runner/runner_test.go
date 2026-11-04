package runner_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionerd/runner"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// TestFoundationBuildNotForceStopped shows that the ways a daemon stops a job
// early interrupt a foundation build's Terraform gracefully, keep its
// provisioner session open, and still report its state.
func TestFoundationBuildNotForceStopped(t *testing.T) {
	t.Parallel()

	t.Run("ForceStop", func(t *testing.T) {
		t.Parallel()
		env := startFoundationApply(t)
		env.runner.ForceStop()

		ctx := testutil.Context(t, testutil.WaitShort)
		testutil.TryReceive(ctx, t, env.provisioner.interrupted)
		select {
		case <-env.runner.Done():
			t.Fatal("the runner finished before Terraform exited")
		default:
		}
		require.Empty(t, env.updater.failedJobs(), "should not fail the job before Terraform exits")
		env.provisioner.release()

		testutil.TryReceive(ctx, t, env.runner.Done())
		failed := env.updater.failedJobs()
		require.Len(t, failed, 1)
		assert.Equal(t, "apply interrupted", failed[0].Error)
		requireCheckpoint(t, failed[0])
	})

	t.Run("Fail", func(t *testing.T) {
		t.Parallel()
		env := startFoundationApply(t)

		// The context bounds only how long Fail waits; the build keeps
		// running.
		expired, cancel := context.WithCancel(context.Background())
		cancel()
		err := env.runner.Fail(expired, &proto.FailedJob{Error: "provisioner daemon is closing"})
		require.ErrorIs(t, err, context.Canceled)

		ctx := testutil.Context(t, testutil.WaitShort)
		testutil.TryReceive(ctx, t, env.provisioner.interrupted)
		require.Empty(t, env.updater.failedJobs(), "should not fail the job before Terraform exits")
		env.provisioner.release()

		testutil.TryReceive(ctx, t, env.runner.Done())
		failed := env.updater.failedJobs()
		require.Len(t, failed, 1)
		assert.Equal(t, "provisioner daemon is closing: apply interrupted", failed[0].Error)
		requireCheckpoint(t, failed[0])
	})
}

func requireCheckpoint(t *testing.T, failed *proto.FailedJob) {
	t.Helper()
	assert.Equal(t, "job", failed.JobId)
	result := failed.GetFoundationBuild()
	require.NotNil(t, result)
	assert.Equal(t, proto.StateDisposition_CHECKPOINT.String(), result.StateDisposition.String())
	assert.Equal(t, []byte(`{"serial": 2}`), result.State)
}

type foundationApplyEnv struct {
	runner      *runner.Runner
	updater     *recordingUpdater
	provisioner *blockingApplyProvisioner
}

// startFoundationApply runs a foundation Apply on a runner and returns once
// Terraform is applying.
func startFoundationApply(t *testing.T) foundationApplyEnv {
	t.Helper()
	env := foundationApplyEnv{
		updater: &recordingUpdater{},
		provisioner: &blockingApplyProvisioner{
			applyStarted: make(chan struct{}),
			interrupted:  make(chan struct{}),
			released:     make(chan struct{}),
		},
	}

	clientPipe, serverPipe := drpcsdk.MemTransportPipe()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = provisionersdk.Serve(ctx, env.provisioner, &provisionersdk.ServeOptions{
			Listener:      serverPipe,
			Logger:        testutil.Logger(t).Named("provisioner"),
			WorkDirectory: t.TempDir(),
		})
	}()
	t.Cleanup(func() {
		env.provisioner.release()
		cancel()
		_ = clientPipe.Close()
		_ = serverPipe.Close()
		<-served
	})

	env.runner = runner.New(context.Background(), &proto.AcquiredJob{
		JobId:                 "job",
		Provisioner:           "terraform",
		TemplateSourceArchive: testutil.CreateTar(t, map[string]string{"main.tf": ""}),
		Type: &proto.AcquiredJob_FoundationBuild_{
			FoundationBuild: &proto.AcquiredJob_FoundationBuild{
				Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
				State:  []byte(`{"serial": 1}`),
				Metadata: &sdkproto.Metadata{
					FoundationId:   "8b0bd1c5-3a3e-4be1-9b87-b4b5b4f5b0f4",
					FoundationName: "network",
				},
			},
		},
	}, runner.Options{
		Updater:             env.updater,
		Logger:              testutil.Logger(t).Named("runner"),
		Provisioner:         sdkproto.NewDRPCProvisionerClient(clientPipe),
		UpdateInterval:      50 * time.Millisecond,
		ForceCancelInterval: time.Millisecond,
		LogDebounceInterval: 10 * time.Millisecond,
		Tracer:              trace.NewNoopTracerProvider().Tracer("noop"),
		Metrics:             provisionerd.NewMetrics(prometheus.NewRegistry()).Runner,
	})
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		env.runner.Run()
	}()
	t.Cleanup(func() {
		env.provisioner.release()
		<-runDone
	})

	testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, env.provisioner.applyStarted)
	return env
}

// recordingUpdater accepts every update and records the job results.
type recordingUpdater struct {
	mu     sync.Mutex
	failed []*proto.FailedJob
}

func (*recordingUpdater) UpdateJob(context.Context, *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
	return &proto.UpdateJobResponse{}, nil
}

func (u *recordingUpdater) FailJob(_ context.Context, failed *proto.FailedJob) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.failed = append(u.failed, failed)
	return nil
}

func (*recordingUpdater) CompleteJob(context.Context, *proto.CompletedJob) error {
	return nil
}

func (u *recordingUpdater) failedJobs() []*proto.FailedJob {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]*proto.FailedJob(nil), u.failed...)
}

// blockingApplyProvisioner plans a foundation build and applies until it is
// interrupted and released, then reports an interrupted apply with
// authoritative state, as Terraform does after a graceful interrupt.
type blockingApplyProvisioner struct {
	applyStarted chan struct{}
	interrupted  chan struct{}
	released     chan struct{}
	releaseOnce  sync.Once
}

func (p *blockingApplyProvisioner) release() {
	p.releaseOnce.Do(func() {
		close(p.released)
	})
}

func (*blockingApplyProvisioner) Init(*provisionersdk.Session, *provisionersdk.InitRequest, <-chan struct{}) *sdkproto.InitComplete {
	return &sdkproto.InitComplete{}
}

func (*blockingApplyProvisioner) Parse(*provisionersdk.Session, *sdkproto.ParseRequest, <-chan struct{}) *sdkproto.ParseComplete {
	return &sdkproto.ParseComplete{Error: "unexpected parse"}
}

func (*blockingApplyProvisioner) Plan(*provisionersdk.Session, *sdkproto.PlanRequest, <-chan struct{}) *sdkproto.PlanComplete {
	return &sdkproto.PlanComplete{FoundationPlanSummary: &sdkproto.FoundationPlanSummary{}}
}

func (p *blockingApplyProvisioner) Apply(_ *provisionersdk.Session, _ *sdkproto.ApplyRequest, canceledOrComplete <-chan struct{}) *sdkproto.ApplyComplete {
	close(p.applyStarted)
	<-canceledOrComplete
	close(p.interrupted)
	<-p.released
	return &sdkproto.ApplyComplete{
		Error:                "apply interrupted",
		State:                []byte(`{"serial": 2}`),
		StateIsAuthoritative: true,
	}
}

func (*blockingApplyProvisioner) Graph(*provisionersdk.Session, *sdkproto.GraphRequest, <-chan struct{}) *sdkproto.GraphComplete {
	return &sdkproto.GraphComplete{Error: "unexpected graph"}
}
