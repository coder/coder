package provisionerd_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/provisionerd"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

func TestFoundationBuild(t *testing.T) {
	t.Parallel()

	inputState := []byte(`{"serial": 1}`)

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_PLAN,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, failed, "should not fail the job")
		require.NotNil(t, completed, "should complete the job")

		result := completed.GetFoundationBuild()
		require.NotNil(t, result)
		assert.True(t, protobuf.Equal(foundationTestSummary(), result.PlanSummary), "plan summary: %v", result.PlanSummary)
		assert.Empty(t, result.State, "a plan reports no state")
		assert.Empty(t, result.Outputs)
		assert.Len(t, result.Timings, 2, "init and plan timings")

		initReq, planReq, applyReq := prov.requests()
		require.NotNil(t, initReq)
		assert.Equal(t, job.TemplateSourceArchive, initReq.TemplateSourceArchive)
		assert.True(t, initReq.OmitModuleFiles)
		require.NotNil(t, planReq)
		assert.True(t, protobuf.Equal(foundationTestMetadata(), planReq.Metadata), "metadata must reach the provisioner unchanged: %v", planReq.Metadata)
		assert.Equal(t, inputState, planReq.State)
		assert.Nil(t, applyReq, "a plan never applies")
	})

	t.Run("PlanFailed", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_PLAN,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			plan: func(<-chan struct{}) *sdkproto.PlanComplete {
				return &sdkproto.PlanComplete{Error: "plan failed"}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_UNCHANGED, inputState)
		assert.Equal(t, "plan failed", failed.Error)
	})

	t.Run("Apply", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		outputs := []*sdkproto.FoundationOutput{{
			Name:  "namespace",
			Value: []byte(`"shared"`),
			Type:  []byte(`"string"`),
		}, {
			Name:      "token",
			Value:     []byte(`"secret"`),
			Type:      []byte(`"string"`),
			Sensitive: true,
		}}
		prov := &foundationTestProvisioner{
			apply: func(<-chan struct{}) *sdkproto.ApplyComplete {
				return &sdkproto.ApplyComplete{
					State:                []byte(`{"serial": 2}`),
					StateIsAuthoritative: true,
					FoundationOutputs:    outputs,
					Timings:              []*sdkproto.Timing{{Stage: "apply"}},
				}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, failed, "should not fail the job")
		require.NotNil(t, completed, "should complete the job")

		result := completed.GetFoundationBuild()
		require.NotNil(t, result)
		assert.Equal(t, []byte(`{"serial": 2}`), result.State)
		require.Len(t, result.Outputs, len(outputs))
		for i := range outputs {
			assert.True(t, protobuf.Equal(outputs[i], result.Outputs[i]), "output %d: %v", i, result.Outputs[i])
		}
		assert.True(t, protobuf.Equal(foundationTestSummary(), result.PlanSummary), "plan summary: %v", result.PlanSummary)
		assert.Len(t, result.Timings, 3, "init, plan, and apply timings")

		_, planReq, applyReq := prov.requests()
		require.NotNil(t, planReq)
		assert.True(t, protobuf.Equal(foundationTestMetadata(), planReq.Metadata), "metadata must reach the provisioner unchanged: %v", planReq.Metadata)
		assert.Equal(t, inputState, planReq.State)
		require.NotNil(t, applyReq)
		assert.True(t, protobuf.Equal(foundationTestMetadata(), applyReq.Metadata), "metadata must reach the provisioner unchanged: %v", applyReq.Metadata)
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		metadata := foundationTestMetadata()
		metadata.WorkspaceTransition = sdkproto.WorkspaceTransition_DESTROY
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action:   proto.FoundationBuildAction_FOUNDATION_DESTROY,
			State:    inputState,
			Metadata: metadata,
		})
		prov := &foundationTestProvisioner{
			apply: func(<-chan struct{}) *sdkproto.ApplyComplete {
				return &sdkproto.ApplyComplete{
					State:                []byte(`{"serial": 2, "resources": []}`),
					StateIsAuthoritative: true,
				}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, failed, "should not fail the job")
		require.NotNil(t, completed, "should complete the job")
		result := completed.GetFoundationBuild()
		require.NotNil(t, result)
		assert.Equal(t, []byte(`{"serial": 2, "resources": []}`), result.State)
		assert.Empty(t, result.Outputs)

		_, planReq, applyReq := prov.requests()
		require.NotNil(t, planReq)
		assert.True(t, protobuf.Equal(metadata, planReq.Metadata), "metadata must reach the provisioner unchanged: %v", planReq.Metadata)
		require.NotNil(t, applyReq)
		assert.True(t, protobuf.Equal(metadata, applyReq.Metadata), "metadata must reach the provisioner unchanged: %v", applyReq.Metadata)
	})

	t.Run("ApplyFailedCheckpoint", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			apply: func(<-chan struct{}) *sdkproto.ApplyComplete {
				return &sdkproto.ApplyComplete{
					Error:                "apply failed",
					State:                []byte(`{"serial": 2}`),
					StateIsAuthoritative: true,
				}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_CHECKPOINT, []byte(`{"serial": 2}`))
		assert.Equal(t, "apply failed", failed.Error)
	})

	t.Run("ApplyFailedUnknown", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			apply: func(<-chan struct{}) *sdkproto.ApplyComplete {
				return &sdkproto.ApplyComplete{
					Error: "terraform was killed",
					State: []byte(`{"serial": 2, "partial": true}`),
				}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_UNKNOWN, []byte(`{"serial": 2, "partial": true}`))
		assert.Equal(t, "terraform was killed", failed.Error)
	})

	t.Run("ApplySucceededWithoutAuthoritativeState", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			apply: func(<-chan struct{}) *sdkproto.ApplyComplete {
				return &sdkproto.ApplyComplete{State: []byte("not json")}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_UNKNOWN, []byte("not json"))
		assert.Contains(t, failed.Error, "could not verify the state")
	})

	t.Run("ApplyPlanFailed", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			plan: func(<-chan struct{}) *sdkproto.PlanComplete {
				return &sdkproto.PlanComplete{Error: "plan failed"}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_UNCHANGED, inputState)
		assert.Equal(t, "plan failed", failed.Error)
		_, _, applyReq := prov.requests()
		assert.Nil(t, applyReq, "should not apply when the plan fails")
	})

	t.Run("MissingPlanSummary", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			plan: func(<-chan struct{}) *sdkproto.PlanComplete {
				return &sdkproto.PlanComplete{}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_UNCHANGED, inputState)
		assert.Contains(t, failed.Error, "did not return a foundation plan summary")
	})

	t.Run("ExpectedPlanMismatch", func(t *testing.T) {
		t.Parallel()
		reviewed := foundationTestSummary()
		reviewed.ResourceChanges[0].Actions = []string{"update"}
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action:       proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:        inputState,
			ExpectedPlan: reviewed,
		})
		prov := &foundationTestProvisioner{}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_UNCHANGED, inputState)
		assert.Contains(t, failed.Error, "differs from the reviewed Plan")
		assert.Contains(t, failed.Error, "resource kubernetes_namespace.shared: reviewed [update], now [create]")
		_, _, applyReq := prov.requests()
		assert.Nil(t, applyReq, "should not apply when the plan differs from the reviewed Plan")
	})

	t.Run("ExpectedPlanMatch", func(t *testing.T) {
		t.Parallel()
		reviewed := foundationTestSummary()
		// after_unknown is not compared.
		reviewed.OutputChanges[0].AfterUnknown = false
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action:       proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:        inputState,
			ExpectedPlan: reviewed,
		})
		prov := &foundationTestProvisioner{
			apply: func(<-chan struct{}) *sdkproto.ApplyComplete {
				return &sdkproto.ApplyComplete{State: []byte(`{"serial": 2}`), StateIsAuthoritative: true}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, failed, "should not fail the job")
		require.NotNil(t, completed.GetFoundationBuild())
		assert.Equal(t, []byte(`{"serial": 2}`), completed.GetFoundationBuild().State)
	})

	t.Run("DenyDestructive", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action:          proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:           inputState,
			DenyDestructive: true,
		})
		prov := &foundationTestProvisioner{
			plan: func(<-chan struct{}) *sdkproto.PlanComplete {
				summary := foundationTestSummary()
				summary.ResourceChanges = append(summary.ResourceChanges, &sdkproto.FoundationPlanSummary_ResourceChange{
					Address: "kubernetes_network_policy.egress",
					Actions: []string{"delete", "create"},
				})
				return &sdkproto.PlanComplete{FoundationPlanSummary: summary}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_UNCHANGED, inputState)
		assert.Contains(t, failed.Error, "deletes or replaces 1 resources")
		assert.Contains(t, failed.Error, "kubernetes_network_policy.egress")
		_, _, applyReq := prov.requests()
		assert.Nil(t, applyReq, "should not apply a destructive plan")
	})

	t.Run("DenyDestructiveWithoutDeletes", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action:          proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:           inputState,
			DenyDestructive: true,
		})
		prov := &foundationTestProvisioner{
			apply: func(<-chan struct{}) *sdkproto.ApplyComplete {
				return &sdkproto.ApplyComplete{State: []byte(`{"serial": 2}`), StateIsAuthoritative: true}
			},
		}
		completed, failed := runFoundationTestJob(t, job, prov)
		require.Nil(t, failed, "should not fail the job")
		require.NotNil(t, completed.GetFoundationBuild())
	})

	t.Run("ConnectFailed", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		job.Provisioner = "missing"
		completed, failed := runFoundationTestJob(t, job, &foundationTestProvisioner{})
		require.Nil(t, completed)
		requireFoundationFailure(t, failed, proto.StateDisposition_UNCHANGED, inputState)
		assert.Contains(t, failed.Error, "failed to connect to provisioner")
	})

	t.Run("CompleteFailedKeepsState", func(t *testing.T) {
		t.Parallel()
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			apply: func(<-chan struct{}) *sdkproto.ApplyComplete {
				return &sdkproto.ApplyComplete{State: []byte(`{"serial": 2}`), StateIsAuthoritative: true}
			},
		}
		daemon := startFoundationTestDaemon(t, job, prov, foundationTestDaemonOptions{
			completeJob: func(context.Context, *proto.CompletedJob) error {
				return xerrors.New("database unavailable")
			},
		})
		daemon.waitAndClose(t)
		require.NotNil(t, daemon.completed.Load(), "should try to complete the job")
		failed := daemon.failed.Load()
		requireFoundationFailure(t, failed, proto.StateDisposition_CHECKPOINT, []byte(`{"serial": 2}`))
		assert.Contains(t, failed.Error, "database unavailable")
	})

	// Cancel shows that a canceled foundation build waits for Terraform to
	// exit, well past ForceCancelInterval, and reports its state.
	t.Run("Cancel", func(t *testing.T) {
		t.Parallel()
		var (
			applyStarted          = make(chan struct{})
			interrupted           = make(chan struct{})
			release               = newReleaser()
			heartbeatsAfterCancel atomic.Int64
			heartbeatsContinued   = make(chan struct{})
		)
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			apply: func(canceledOrComplete <-chan struct{}) *sdkproto.ApplyComplete {
				close(applyStarted)
				<-canceledOrComplete
				close(interrupted)
				<-release.ch
				return &sdkproto.ApplyComplete{
					Error:                "apply interrupted",
					State:                []byte(`{"serial": 2}`),
					StateIsAuthoritative: true,
				}
			},
		}
		daemon := startFoundationTestDaemon(t, job, prov, foundationTestDaemonOptions{
			updateJob: func(_ context.Context, update *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
				resp := &proto.UpdateJobResponse{}
				select {
				case <-applyStarted:
					resp.Canceled = true
				default:
				}
				select {
				case <-interrupted:
					if len(update.Logs) == 0 && heartbeatsAfterCancel.Add(1) == 3 {
						close(heartbeatsContinued)
					}
				default:
				}
				return resp, nil
			},
		}, func(o *provisionerd.Options) {
			o.ForceCancelInterval = time.Millisecond
		})
		// Unblock the provisioner before the daemon is cleaned up if the
		// test fails early.
		t.Cleanup(release.release)

		testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, interrupted)
		// Heartbeats continue while Terraform exits, so the job reaper
		// does not reap the build, and nothing has been reported yet.
		testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, heartbeatsContinued)
		require.Nil(t, daemon.failed.Load(), "should wait for Terraform to exit")
		release.release()

		daemon.waitAndClose(t)
		require.Nil(t, daemon.completed.Load())
		failed := daemon.failed.Load()
		requireFoundationFailure(t, failed, proto.StateDisposition_CHECKPOINT, []byte(`{"serial": 2}`))
		assert.Equal(t, "apply interrupted", failed.Error)
	})

	// HeartbeatFailure shows that losing coderd interrupts Terraform, waits
	// for it to exit, and reports its state, instead of failing the job
	// without state.
	t.Run("HeartbeatFailure", func(t *testing.T) {
		t.Parallel()
		var (
			applyStarted = make(chan struct{})
			interrupted  = make(chan struct{})
			release      = newReleaser()
		)
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			apply: func(canceledOrComplete <-chan struct{}) *sdkproto.ApplyComplete {
				close(applyStarted)
				<-canceledOrComplete
				close(interrupted)
				<-release.ch
				return &sdkproto.ApplyComplete{
					Error:                "apply interrupted",
					State:                []byte(`{"serial": 2}`),
					StateIsAuthoritative: true,
				}
			},
		}
		daemon := startFoundationTestDaemon(t, job, prov, foundationTestDaemonOptions{
			updateJob: func(context.Context, *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
				select {
				case <-applyStarted:
					return nil, xerrors.New("coderd is unavailable")
				default:
					return &proto.UpdateJobResponse{}, nil
				}
			},
		})
		t.Cleanup(release.release)

		testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, interrupted)
		require.Nil(t, daemon.failed.Load(), "should wait for Terraform to exit")
		release.release()

		daemon.waitAndClose(t)
		failed := daemon.failed.Load()
		requireFoundationFailure(t, failed, proto.StateDisposition_CHECKPOINT, []byte(`{"serial": 2}`))
		assert.Contains(t, failed.Error, "send periodic update")
		assert.Contains(t, failed.Error, "apply interrupted")
	})

	// Close shows that closing the daemon does not force-stop a foundation
	// build: Close interrupts Terraform and waits for its state to be
	// reported, however long Terraform takes to exit.
	t.Run("Close", func(t *testing.T) {
		t.Parallel()
		var (
			applyStarted        = make(chan struct{})
			interrupted         = make(chan struct{})
			release             = newReleaser()
			heartbeats          atomic.Int64
			heartbeatsContinued = make(chan struct{})
		)
		job := foundationTestJob(t, &proto.AcquiredJob_FoundationBuild{
			Action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			State:  inputState,
		})
		prov := &foundationTestProvisioner{
			apply: func(canceledOrComplete <-chan struct{}) *sdkproto.ApplyComplete {
				close(applyStarted)
				<-canceledOrComplete
				close(interrupted)
				<-release.ch
				return &sdkproto.ApplyComplete{
					Error:                "apply interrupted",
					State:                []byte(`{"serial": 2}`),
					StateIsAuthoritative: true,
				}
			},
		}
		// Daemons give other jobs a second to fail when closing, then
		// force-stop them. Heartbeats come at least 50ms apart, so 30 of
		// them after the interrupt outlast that second.
		daemon := startFoundationTestDaemon(t, job, prov, foundationTestDaemonOptions{
			updateJob: func(_ context.Context, update *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
				select {
				case <-interrupted:
					if len(update.Logs) == 0 && heartbeats.Add(1) == 30 {
						close(heartbeatsContinued)
					}
				default:
				}
				return &proto.UpdateJobResponse{}, nil
			},
		})
		t.Cleanup(release.release)
		ctx := testutil.Context(t, testutil.WaitShort)
		testutil.TryReceive(ctx, t, applyStarted)

		closed := make(chan error, 1)
		go func() {
			closed <- daemon.server.Close()
		}()
		testutil.TryReceive(ctx, t, interrupted)
		testutil.TryReceive(ctx, t, heartbeatsContinued)
		select {
		case err := <-closed:
			t.Fatalf("Close returned before the foundation build reported its result: %v", err)
		default:
		}
		require.Nil(t, daemon.failed.Load(), "should wait for Terraform to exit")
		release.release()

		require.NoError(t, testutil.TryReceive(ctx, t, closed))
		failed := daemon.failed.Load()
		requireFoundationFailure(t, failed, proto.StateDisposition_CHECKPOINT, []byte(`{"serial": 2}`))
		assert.Contains(t, failed.Error, "provisioner daemon was shutdown gracefully")
	})
}

// foundationTestMetadata is what coderd sends for a foundation build: no
// workspace or template fields, which the Terraform provisioner relies on.
func foundationTestMetadata() *sdkproto.Metadata {
	return &sdkproto.Metadata{
		CoderUrl:              "https://coder.example.com",
		WorkspaceTransition:   sdkproto.WorkspaceTransition_START,
		FoundationId:          "8b0bd1c5-3a3e-4be1-9b87-b4b5b4f5b0f4",
		FoundationName:        "network",
		FoundationTemplateIds: []string{"f0ba7b0e-8ef8-4d3e-a6c8-2c5e1c4f0e5d"},
	}
}

func foundationTestSummary() *sdkproto.FoundationPlanSummary {
	return &sdkproto.FoundationPlanSummary{
		ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{{
			Address: "kubernetes_namespace.shared",
			Actions: []string{"create"},
		}},
		OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{{
			Name:         "namespace",
			Actions:      []string{"create"},
			AfterUnknown: true,
		}},
	}
}

func foundationTestJob(t *testing.T, build *proto.AcquiredJob_FoundationBuild) *proto.AcquiredJob {
	t.Helper()
	if build.Metadata == nil {
		build.Metadata = foundationTestMetadata()
	}
	return &proto.AcquiredJob{
		JobId:       "test",
		Provisioner: "someprovisioner",
		TemplateSourceArchive: testutil.CreateTar(t, map[string]string{
			"main.tf": `output "namespace" { value = "shared" }`,
		}),
		Type: &proto.AcquiredJob_FoundationBuild_{FoundationBuild: build},
	}
}

// releaser blocks a fake provisioner until it is released. Tests also
// release it on cleanup, so that a failing test does not leave the
// provisioner blocked while the daemon is cleaned up.
type releaser struct {
	once sync.Once
	ch   chan struct{}
}

func newReleaser() *releaser {
	return &releaser{ch: make(chan struct{})}
}

func (r *releaser) release() {
	r.once.Do(func() {
		close(r.ch)
	})
}

func requireFoundationFailure(t *testing.T, failed *proto.FailedJob, disposition proto.StateDisposition, state []byte) {
	t.Helper()
	require.NotNil(t, failed, "should fail the job")
	assert.Equal(t, "test", failed.JobId)
	result := failed.GetFoundationBuild()
	require.NotNil(t, result, "a failed foundation build must report its state disposition")
	assert.Equal(t, disposition.String(), result.StateDisposition.String())
	assert.Equal(t, state, result.State)
}

// foundationTestProvisioner is a fake provisioner for foundation builds that
// records the requests it receives. Plans return foundationTestSummary unless
// plan is set, and applying fails the test unless apply is set.
type foundationTestProvisioner struct {
	plan  func(canceledOrComplete <-chan struct{}) *sdkproto.PlanComplete
	apply func(canceledOrComplete <-chan struct{}) *sdkproto.ApplyComplete

	mu       sync.Mutex
	initReq  *sdkproto.InitRequest
	planReq  *sdkproto.PlanRequest
	applyReq *sdkproto.ApplyRequest
}

func (p *foundationTestProvisioner) requests() (*sdkproto.InitRequest, *sdkproto.PlanRequest, *sdkproto.ApplyRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.initReq, p.planReq, p.applyReq
}

func (p *foundationTestProvisioner) server(t *testing.T) provisionerTestServer {
	return provisionerTestServer{
		init: func(_ *provisionersdk.Session, r *provisionersdk.InitRequest, _ <-chan struct{}) *sdkproto.InitComplete {
			p.mu.Lock()
			p.initReq = r.InitRequest
			p.mu.Unlock()
			return &sdkproto.InitComplete{Timings: []*sdkproto.Timing{{Stage: "init"}}}
		},
		plan: func(_ *provisionersdk.Session, r *sdkproto.PlanRequest, canceledOrComplete <-chan struct{}) *sdkproto.PlanComplete {
			p.mu.Lock()
			p.planReq = r
			p.mu.Unlock()
			if p.plan != nil {
				return p.plan(canceledOrComplete)
			}
			return &sdkproto.PlanComplete{
				FoundationPlanSummary: foundationTestSummary(),
				Timings:               []*sdkproto.Timing{{Stage: "plan"}},
			}
		},
		apply: func(_ *provisionersdk.Session, r *sdkproto.ApplyRequest, canceledOrComplete <-chan struct{}) *sdkproto.ApplyComplete {
			p.mu.Lock()
			p.applyReq = r
			p.mu.Unlock()
			if p.apply == nil {
				t.Error("should not apply")
				return &sdkproto.ApplyComplete{Error: "unexpected apply"}
			}
			return p.apply(canceledOrComplete)
		},
		graph: func(*provisionersdk.Session, *sdkproto.GraphRequest, <-chan struct{}) *sdkproto.GraphComplete {
			t.Error("foundation builds do not graph")
			return &sdkproto.GraphComplete{Error: "unexpected graph"}
		},
	}
}

type foundationTestDaemonOptions struct {
	// updateJob defaults to accepting every update.
	updateJob func(context.Context, *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error)
	// completeJob defaults to accepting the result.
	completeJob func(context.Context, *proto.CompletedJob) error
}

// foundationTestDaemon runs one foundation build job and records what the
// daemon reported to coderd. Each result can be reported at most once.
type foundationTestDaemon struct {
	server    *provisionerd.Server
	acq       *acquireOne
	failed    atomic.Pointer[proto.FailedJob]
	completed atomic.Pointer[proto.CompletedJob]
}

func startFoundationTestDaemon(
	t *testing.T,
	job *proto.AcquiredJob,
	prov *foundationTestProvisioner,
	opts foundationTestDaemonOptions,
	mutateOptions ...func(*provisionerd.Options),
) *foundationTestDaemon {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
	})
	daemon := &foundationTestDaemon{acq: newAcquireOne(t, job)}
	daemon.server = createProvisionerd(t, func(context.Context) (proto.DRPCProvisionerDaemonClient, error) {
		return createProvisionerDaemonClient(t, done, provisionerDaemonTestServer{
			acquireJobWithCancel: daemon.acq.acquireWithCancel,
			updateJob: func(ctx context.Context, update *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
				if opts.updateJob != nil {
					return opts.updateJob(ctx, update)
				}
				return &proto.UpdateJobResponse{}, nil
			},
			failJob: func(_ context.Context, failed *proto.FailedJob) (*proto.Empty, error) {
				assert.Nil(t, daemon.failed.Swap(failed), "should fail the job once")
				return &proto.Empty{}, nil
			},
			completeJob: func(ctx context.Context, completed *proto.CompletedJob) (*proto.Empty, error) {
				assert.Nil(t, daemon.completed.Swap(completed), "should complete the job once")
				if opts.completeJob != nil {
					if err := opts.completeJob(ctx, completed); err != nil {
						return nil, err
					}
				}
				return &proto.Empty{}, nil
			},
		}), nil
	}, provisionerd.LocalProvisioners{
		"someprovisioner": createProvisionerClient(t, done, prov.server(t)),
	}, mutateOptions...)
	return daemon
}

// waitAndClose waits until the daemon finished the job and closes it.
func (d *foundationTestDaemon) waitAndClose(t *testing.T) {
	t.Helper()
	require.Condition(t, closedWithin(d.acq.complete, testutil.WaitShort))
	require.NoError(t, d.server.Close())
}

// runFoundationTestJob runs one foundation build job and returns what the
// daemon reported to coderd.
func runFoundationTestJob(t *testing.T, job *proto.AcquiredJob, prov *foundationTestProvisioner) (*proto.CompletedJob, *proto.FailedJob) {
	t.Helper()
	daemon := startFoundationTestDaemon(t, job, prov, foundationTestDaemonOptions{})
	daemon.waitAndClose(t)
	return daemon.completed.Load(), daemon.failed.Load()
}
