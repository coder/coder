package provisionerd_test

import (
	"context"
	"crypto/sha256"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	"google.golang.org/protobuf/encoding/prototext"
	protobuf "google.golang.org/protobuf/proto"

	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionerd/runner"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// foundationProvisioner is a provisioner that records what a foundation
// build sends it, and answers with what the test gives it.
type foundationProvisioner struct {
	initComplete  *sdkproto.InitComplete
	planComplete  *sdkproto.PlanComplete
	applyComplete *sdkproto.ApplyComplete

	mu sync.Mutex // Protects following.
	// steps are the requests in their order.
	steps  []string
	config *sdkproto.Config
	init   *provisionersdk.InitRequest
	plan   *sdkproto.PlanRequest
	apply  *sdkproto.ApplyRequest
}

func (p *foundationProvisioner) step(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = append(p.steps, name)
}

func (p *foundationProvisioner) server() provisionerTestServer {
	return provisionerTestServer{
		init: func(s *provisionersdk.Session, r *provisionersdk.InitRequest, _ <-chan struct{}) *sdkproto.InitComplete {
			p.step("init")
			p.mu.Lock()
			defer p.mu.Unlock()
			p.config, p.init = s.Config, r
			return p.initComplete
		},
		parse: func(*provisionersdk.Session, *sdkproto.ParseRequest, <-chan struct{}) *sdkproto.ParseComplete {
			p.step("parse")
			return &sdkproto.ParseComplete{}
		},
		plan: func(_ *provisionersdk.Session, r *sdkproto.PlanRequest, _ <-chan struct{}) *sdkproto.PlanComplete {
			p.step("plan")
			p.mu.Lock()
			defer p.mu.Unlock()
			p.plan = r
			return p.planComplete
		},
		apply: func(s *provisionersdk.Session, r *sdkproto.ApplyRequest, _ <-chan struct{}) *sdkproto.ApplyComplete {
			p.step("apply")
			s.ProvisionLog(sdkproto.LogLevel_INFO, "a line of the apply")
			p.mu.Lock()
			defer p.mu.Unlock()
			p.apply = r
			return p.applyComplete
		},
		graph: func(*provisionersdk.Session, *sdkproto.GraphRequest, <-chan struct{}) *sdkproto.GraphComplete {
			p.step("graph")
			return &sdkproto.GraphComplete{}
		},
	}
}

// applyFailingProvisioner is a provisioner whose sessions fail at the apply
// step: at the request when failRequest is set, and else at the answer to
// it.
type applyFailingProvisioner struct {
	sdkproto.DRPCProvisionerClient
	failRequest bool
}

func (p applyFailingProvisioner) Session(ctx context.Context) (sdkproto.DRPCProvisioner_SessionClient, error) {
	session, err := p.DRPCProvisionerClient.Session(ctx)
	if err != nil {
		return nil, err
	}
	return &applyFailingSession{DRPCProvisioner_SessionClient: session, failRequest: p.failRequest}, nil
}

type applyFailingSession struct {
	sdkproto.DRPCProvisioner_SessionClient
	failRequest bool
	// applyRequested is set once the daemon sent the apply request, which
	// never reaches the provisioner.
	applyRequested atomic.Bool
}

func (s *applyFailingSession) Send(request *sdkproto.Request) error {
	if request.GetApply() == nil {
		return s.DRPCProvisioner_SessionClient.Send(request)
	}
	if s.failRequest {
		return xerrors.New("the session failed")
	}
	s.applyRequested.Store(true)
	return nil
}

func (s *applyFailingSession) Recv() (*sdkproto.Response, error) {
	if s.applyRequested.Load() {
		return nil, xerrors.New("the session failed")
	}
	return s.DRPCProvisioner_SessionClient.Recv()
}

// foundationRun is what a daemon sent to coderd while it ran a job.
type foundationRun struct {
	completed *proto.CompletedJob
	failed    *proto.FailedJob
	logs      []*proto.Log
	// uploaded is the file the daemon uploaded, if it uploaded one.
	uploaded []byte
}

// stages returns the stages that the daemon itself logged, in their order.
func (r foundationRun) stages() []string {
	var stages []string
	for _, log := range r.logs {
		if log.GetSource() == proto.LogSource_PROVISIONER_DAEMON {
			stages = append(stages, log.GetStage())
		}
	}
	return stages
}

// runFoundationJob has a daemon run the job with the provisioners, until it
// sends the job's result. coderd serves the files by their IDs.
func runFoundationJob(t *testing.T, job *proto.AcquiredJob, provisioners provisionerd.LocalProvisioners, files map[string][]byte) foundationRun {
	t.Helper()

	ctx := testutil.Context(t, testutil.WaitLong)
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	var (
		mu    sync.Mutex
		run   foundationRun
		ended = make(chan struct{})
		end   sync.Once
	)
	coderd := provisionerDaemonTestServer{
		acquireJobWithCancel: newAcquireOne(t, job).acquireWithCancel,
		updateJob: func(_ context.Context, update *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			run.logs = append(run.logs, update.GetLogs()...)
			return &proto.UpdateJobResponse{}, nil
		},
		completeJob: func(_ context.Context, completed *proto.CompletedJob) (*proto.Empty, error) {
			mu.Lock()
			defer mu.Unlock()
			run.completed = completed
			end.Do(func() { close(ended) })
			return &proto.Empty{}, nil
		},
		failJob: func(_ context.Context, failed *proto.FailedJob) (*proto.Empty, error) {
			mu.Lock()
			defer mu.Unlock()
			run.failed = failed
			end.Do(func() { close(ended) })
			return &proto.Empty{}, nil
		},
		uploadFile: func(stream proto.DRPCProvisionerDaemon_UploadFileStream) error {
			file, err := provisionersdk.HandleReceivingDataUpload(stream)
			if err != nil {
				return err
			}
			data, err := file.Complete()
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			run.uploaded = data
			return stream.SendAndClose(&proto.Empty{})
		},
		downloadFile: func(request *proto.FileRequest, stream proto.DRPCProvisionerDaemon_DownloadFileStream) error {
			data, ok := files[request.GetFileId()]
			if !ok || request.GetUploadType() != sdkproto.DataUploadType_UPLOAD_TYPE_MODULE_FILES {
				return xerrors.Errorf("no module files %q", request.GetFileId())
			}
			upload, chunks, err := sdkproto.BytesToDataUpload(sdkproto.DataUploadType_UPLOAD_TYPE_MODULE_FILES, data)
			if err != nil {
				return err
			}
			err = stream.Send(&sdkproto.FileUpload{Type: &sdkproto.FileUpload_DataUpload{DataUpload: upload}})
			if err != nil {
				return err
			}
			for _, chunk := range chunks {
				err = stream.Send(&sdkproto.FileUpload{Type: &sdkproto.FileUpload_ChunkPiece{ChunkPiece: chunk}})
				if err != nil {
					return err
				}
			}
			return nil
		},
	}
	daemon := createProvisionerd(t, func(context.Context) (proto.DRPCProvisionerDaemonClient, error) {
		return createProvisionerDaemonClient(t, done, coderd), nil
	}, provisioners)

	testutil.TryReceive(ctx, t, ended)
	require.NoError(t, daemon.Close())
	mu.Lock()
	defer mu.Unlock()
	return run
}

// foundationJob returns a job of a foundation build with the action.
func foundationJob(action proto.FoundationBuildAction) *proto.AcquiredJob {
	return &proto.AcquiredJob{
		JobId:                 "job",
		Provisioner:           "someprovisioner",
		TemplateSourceArchive: []byte("the files of the version"),
		Type: &proto.AcquiredJob_FoundationBuild_{
			FoundationBuild: &proto.AcquiredJob_FoundationBuild{
				FoundationBuildId: "build",
				Action:            action,
				State:             []byte("state"),
				Metadata: &sdkproto.Metadata{
					CoderUrl:       "https://coder.example.com",
					FoundationId:   "foundation",
					FoundationName: "network",
				},
			},
		},
	}
}

func requireProto(t *testing.T, want, got protobuf.Message) {
	t.Helper()
	require.Equal(t, prototext.Format(want), prototext.Format(got))
}

func TestFoundationBuild(t *testing.T) {
	t.Parallel()

	timing := func(action string) []*sdkproto.Timing {
		return []*sdkproto.Timing{{Action: action}}
	}
	summary := &sdkproto.FoundationPlanSummary{
		ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{{Address: "terraform_data.network", Actions: []string{"create"}}},
	}
	outputs := []*sdkproto.FoundationOutput{{Name: "cidr", Type: []byte(`"string"`), Value: []byte(`"10.0.0.0/16"`)}}

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		job := foundationJob(proto.FoundationBuildAction_FOUNDATION_PLAN)
		provisioner := &foundationProvisioner{
			initComplete: &sdkproto.InitComplete{ModuleFiles: []byte("module files"), Timings: timing("init")},
			planComplete: &sdkproto.PlanComplete{
				FoundationPlanFile:    []byte("plan file"),
				FoundationPlanSummary: summary,
				FoundationPlanDiff:    "the rendering",
				Timings:               timing("plan"),
			},
		}

		run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
			"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner.server()),
		}, nil)

		require.Nil(t, run.failed, run.failed.GetError())
		requireProto(t, &proto.CompletedJob{
			JobId: "job",
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				PlanFile:    []byte("plan file"),
				PlanSummary: summary,
				PlanDiff:    "the rendering",
				Timings:     append(timing("init"), timing("plan")...),
				ModuleFiles: []byte("module files"),
			}},
		}, run.completed)
		require.Nil(t, run.uploaded)
		require.Contains(t, run.stages(), "Planning foundation")

		require.Equal(t, []string{"init", "plan"}, provisioner.steps)
		requireProto(t, &sdkproto.Config{FoundationBuild: true}, provisioner.config)
		requireProto(t, &sdkproto.InitRequest{
			TemplateSourceArchive: []byte("the files of the version"),
			InitialModuleTarHash:  []byte{},
			State:                 []byte("state"),
		}, provisioner.init.InitRequest)
		require.Empty(t, provisioner.init.ModuleArchive)
		requireProto(t, &sdkproto.PlanRequest{Metadata: job.GetFoundationBuild().GetMetadata()}, provisioner.plan)
	})

	t.Run("Apply", func(t *testing.T) {
		t.Parallel()
		job := foundationJob(proto.FoundationBuildAction_FOUNDATION_APPLY)
		job.GetFoundationBuild().PlanFile = []byte("plan file")
		job.GetFoundationBuild().PlanModuleFilesId = "the module files of the plan"
		provisioner := &foundationProvisioner{
			initComplete:  &sdkproto.InitComplete{Timings: timing("init")},
			applyComplete: &sdkproto.ApplyComplete{State: []byte("new state"), FoundationOutputs: outputs, Timings: timing("apply")},
		}

		run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
			"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner.server()),
		}, map[string][]byte{"the module files of the plan": []byte("module files")})

		require.Nil(t, run.failed, run.failed.GetError())
		requireProto(t, &proto.CompletedJob{
			JobId: "job",
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State:   []byte("new state"),
				Outputs: outputs,
				Timings: append(timing("init"), timing("apply")...),
			}},
		}, run.completed)
		require.Contains(t, run.stages(), "Applying foundation")
		// The provisioner's line is in the log, under the stage.
		var lines []string
		for _, log := range run.logs {
			if log.GetSource() == proto.LogSource_PROVISIONER {
				lines = append(lines, log.GetStage()+": "+log.GetOutput())
			}
		}
		require.Equal(t, []string{"Applying foundation: a line of the apply"}, lines)

		require.Equal(t, []string{"init", "apply"}, provisioner.steps)
		requireProto(t, &sdkproto.Config{FoundationBuild: true}, provisioner.config)
		require.Equal(t, "state", string(provisioner.init.GetState()))
		require.True(t, provisioner.init.GetOmitModuleFiles())
		require.Equal(t, "module files", string(provisioner.init.ModuleArchive))
		requireProto(t, &sdkproto.ApplyRequest{
			Metadata:           job.GetFoundationBuild().GetMetadata(),
			FoundationPlanFile: []byte("plan file"),
		}, provisioner.apply)
	})

	// A Destroy is an Apply with no outputs in its result. Its Plan saved
	// no module files.
	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		job := foundationJob(proto.FoundationBuildAction_FOUNDATION_DESTROY)
		job.GetFoundationBuild().PlanFile = []byte("plan file")
		provisioner := &foundationProvisioner{
			initComplete:  &sdkproto.InitComplete{},
			applyComplete: &sdkproto.ApplyComplete{State: []byte("new state"), FoundationOutputs: outputs},
		}

		run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
			"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner.server()),
		}, nil)

		require.Nil(t, run.failed, run.failed.GetError())
		requireProto(t, &proto.CompletedJob{
			JobId: "job",
			Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
				State: []byte("new state"),
			}},
		}, run.completed)
		require.Contains(t, run.stages(), "Destroying foundation")
		require.Equal(t, []string{"init", "apply"}, provisioner.steps)
		require.Empty(t, provisioner.init.ModuleArchive)
	})

	// Every failure has the type of a foundation build. It holds the state
	// once the apply step started, and what a Plan left behind.
	for _, tc := range []struct {
		name        string
		action      proto.FoundationBuildAction
		job         func(job *proto.AcquiredJob)
		provisioner *foundationProvisioner
		want        *proto.FailedJob
		steps       []string
	}{
		{
			name:        "InitOfAPlanFails",
			action:      proto.FoundationBuildAction_FOUNDATION_PLAN,
			provisioner: &foundationProvisioner{initComplete: &sdkproto.InitComplete{Error: "init failed", Timings: timing("init")}},
			want: &proto.FailedJob{JobId: "job", Error: "init failed", Type: &proto.FailedJob_FoundationBuild_{
				FoundationBuild: &proto.FailedJob_FoundationBuild{Timings: timing("init")},
			}},
			steps: []string{"init"},
		},
		{
			name:   "PlanFails",
			action: proto.FoundationBuildAction_FOUNDATION_PLAN,
			provisioner: &foundationProvisioner{
				initComplete: &sdkproto.InitComplete{Timings: timing("init")},
				planComplete: &sdkproto.PlanComplete{
					Error:                 "plan failed",
					FoundationPlanSummary: summary,
					FoundationPlanDiff:    "the rendering",
					Timings:               timing("plan"),
				},
			},
			want: &proto.FailedJob{JobId: "job", Error: "plan failed", Type: &proto.FailedJob_FoundationBuild_{
				FoundationBuild: &proto.FailedJob_FoundationBuild{
					Timings:     append(timing("init"), timing("plan")...),
					PlanDiff:    "the rendering",
					PlanSummary: summary,
				},
			}},
			steps: []string{"init", "plan"},
		},
		{
			// The job has a state, and the build did not reach its apply step.
			name:        "InitOfAnApplyFails",
			action:      proto.FoundationBuildAction_FOUNDATION_APPLY,
			provisioner: &foundationProvisioner{initComplete: &sdkproto.InitComplete{Error: "init failed"}},
			want: &proto.FailedJob{JobId: "job", Error: "init failed", Type: &proto.FailedJob_FoundationBuild_{
				FoundationBuild: &proto.FailedJob_FoundationBuild{},
			}},
			steps: []string{"init"},
		},
		{
			name:   "ApplyFails",
			action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			provisioner: &foundationProvisioner{
				initComplete:  &sdkproto.InitComplete{Timings: timing("init")},
				applyComplete: &sdkproto.ApplyComplete{Error: "apply failed", State: []byte("new state"), Timings: timing("apply")},
			},
			want: &proto.FailedJob{JobId: "job", Error: "apply failed", Type: &proto.FailedJob_FoundationBuild_{
				FoundationBuild: &proto.FailedJob_FoundationBuild{
					State:   []byte("new state"),
					Timings: append(timing("init"), timing("apply")...),
				},
			}},
			steps: []string{"init", "apply"},
		},
		{
			name:   "ModuleFilesOfThePlanNotServed",
			action: proto.FoundationBuildAction_FOUNDATION_APPLY,
			job: func(job *proto.AcquiredJob) {
				job.GetFoundationBuild().PlanModuleFilesId = "not served"
			},
			provisioner: &foundationProvisioner{},
			want: &proto.FailedJob{
				JobId: "job",
				Error: `download the module files of the plan: download file not served: failed to handle receiving data upload: receive file download: no module files "not served"`,
				Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{}},
			},
		},
		{
			name:        "UnknownAction",
			action:      proto.FoundationBuildAction(99),
			provisioner: &foundationProvisioner{},
			want: &proto.FailedJob{
				JobId: "job",
				Error: `unknown foundation build action "99"; ensure your provisioner daemon is up-to-date`,
				Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{}},
			},
		},
		{
			name:   "NoSuchProvisioner",
			action: proto.FoundationBuildAction_FOUNDATION_PLAN,
			job: func(job *proto.AcquiredJob) {
				job.Provisioner = "another"
			},
			provisioner: &foundationProvisioner{},
			want: &proto.FailedJob{
				JobId: "job",
				Error: `failed to connect to provisioner: missing provisioner type another`,
				Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			job := foundationJob(tc.action)
			if tc.job != nil {
				tc.job(job)
			}

			run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
				"someprovisioner": createProvisionerClient(t, make(chan struct{}), tc.provisioner.server()),
			}, nil)

			require.Nil(t, run.completed)
			requireProto(t, tc.want, run.failed)
			require.Equal(t, tc.steps, tc.provisioner.steps)
		})
	}

	// The failure of another job has no foundation build in it.
	t.Run("NotAFoundationBuild", func(t *testing.T) {
		t.Parallel()
		job := &proto.AcquiredJob{
			JobId:       "job",
			Provisioner: "someprovisioner",
			Type: &proto.AcquiredJob_TemplateImport_{TemplateImport: &proto.AcquiredJob_TemplateImport{
				Metadata: &sdkproto.Metadata{},
			}},
		}
		provisioner := &foundationProvisioner{initComplete: &sdkproto.InitComplete{Error: "init failed"}}

		run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
			"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner.server()),
		}, nil)

		requireProto(t, &proto.FailedJob{JobId: "job", Error: "template import init error: init failed"}, run.failed)
	})

	// The module archive is too large for the result, and the rest fits.
	t.Run("ModuleFilesUploaded", func(t *testing.T) {
		t.Parallel()
		moduleFiles := make([]byte, 20<<20)
		planFile := make([]byte, 20<<20)
		provisioner := &foundationProvisioner{
			initComplete: &sdkproto.InitComplete{ModuleFiles: moduleFiles},
			planComplete: &sdkproto.PlanComplete{FoundationPlanFile: planFile},
		}

		run := runFoundationJob(t, foundationJob(proto.FoundationBuildAction_FOUNDATION_PLAN), provisionerd.LocalProvisioners{
			"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner.server()),
		}, nil)

		require.Nil(t, run.failed, run.failed.GetError())
		require.Len(t, run.uploaded, len(moduleFiles))
		completed := run.completed.GetFoundationBuild()
		require.Empty(t, completed.GetModuleFiles())
		hash := sha256.Sum256(moduleFiles)
		require.Equal(t, hash[:], completed.GetModuleFilesHash())
		require.Len(t, completed.GetPlanFile(), len(planFile))
	})

	// A result of more than 4 MiB that fits keeps its module archive.
	t.Run("ModuleFilesNotUploaded", func(t *testing.T) {
		t.Parallel()
		moduleFiles := make([]byte, 3<<20)
		planFile := make([]byte, 3<<20)
		provisioner := &foundationProvisioner{
			initComplete: &sdkproto.InitComplete{ModuleFiles: moduleFiles},
			planComplete: &sdkproto.PlanComplete{FoundationPlanFile: planFile},
		}

		run := runFoundationJob(t, foundationJob(proto.FoundationBuildAction_FOUNDATION_PLAN), provisionerd.LocalProvisioners{
			"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner.server()),
		}, nil)

		require.Nil(t, run.failed, run.failed.GetError())
		require.Nil(t, run.uploaded)
		completed := run.completed.GetFoundationBuild()
		require.Len(t, completed.GetModuleFiles(), len(moduleFiles))
		require.Empty(t, completed.GetModuleFilesHash())
		require.Len(t, completed.GetPlanFile(), len(planFile))
	})

	// A failure of more than 4 MiB is delivered as it is, with its state.
	t.Run("FailureOverFourMiB", func(t *testing.T) {
		t.Parallel()
		job := foundationJob(proto.FoundationBuildAction_FOUNDATION_APPLY)
		job.GetFoundationBuild().PlanFile = []byte("plan file")
		state := make([]byte, 5<<20)
		provisioner := &foundationProvisioner{
			initComplete:  &sdkproto.InitComplete{},
			applyComplete: &sdkproto.ApplyComplete{Error: "apply failed", State: state},
		}

		run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
			"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner.server()),
		}, nil)

		require.Nil(t, run.completed)
		require.Equal(t, "apply failed", run.failed.GetError())
		require.Len(t, run.failed.GetFoundationBuild().GetState(), len(state))
	})

	// The session with the provisioner fails at the apply step: at the
	// request, or at the answer to it.
	for _, tc := range []struct {
		name        string
		failRequest bool
		want        string
	}{
		{name: "ApplyRequestFails", failRequest: true, want: "send foundation apply request: the session failed"},
		{name: "ApplyResponseFails", want: "receive foundation apply response: the session failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			job := foundationJob(proto.FoundationBuildAction_FOUNDATION_APPLY)
			job.GetFoundationBuild().PlanFile = []byte("plan file")
			provisioner := &foundationProvisioner{initComplete: &sdkproto.InitComplete{}}

			run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
				"someprovisioner": applyFailingProvisioner{
					DRPCProvisionerClient: createProvisionerClient(t, make(chan struct{}), provisioner.server()),
					failRequest:           tc.failRequest,
				},
			}, nil)

			require.Nil(t, run.completed)
			requireProto(t, &proto.FailedJob{JobId: "job", Error: tc.want, Type: &proto.FailedJob_FoundationBuild_{
				FoundationBuild: &proto.FailedJob_FoundationBuild{},
			}}, run.failed)
			require.Equal(t, []string{"init"}, provisioner.steps)
		})
	}

	// The provisioner's answer fits in a message, and with the job's ID
	// around it the result does not.
	for _, tc := range []struct {
		name  string
		apply *sdkproto.ApplyComplete
	}{
		{name: "ResultTooLarge", apply: &sdkproto.ApplyComplete{Timings: timing("apply")}},
		{name: "FailureTooLarge", apply: &sdkproto.ApplyComplete{Error: "apply failed", Timings: timing("apply")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			job := foundationJob(proto.FoundationBuildAction_FOUNDATION_APPLY)
			job.JobId = strings.Repeat("j", 256)
			job.GetFoundationBuild().PlanFile = []byte("plan file")
			tc.apply.State = make([]byte, drpcsdk.MaxProvisionerMessageSize-128)
			provisioner := &foundationProvisioner{
				initComplete:  &sdkproto.InitComplete{},
				applyComplete: tc.apply,
			}

			run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
				"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner.server()),
			}, nil)

			require.Nil(t, run.completed)
			require.Regexp(t, `^result is \d+ bytes, above the `+strconv.Itoa(drpcsdk.MaxProvisionerMessageSize)+` byte message limit$`, run.failed.GetError())
			requireProto(t, &proto.FailedJob_FoundationBuild{Timings: timing("apply")}, run.failed.GetFoundationBuild())
			require.Equal(t, []string{"init", "apply"}, provisioner.steps)
		})
	}
}

// foundationStep is what the provisioner does in the last step of a
// foundation build: the plan step of a Plan, and the apply step of an Apply
// or a Destroy. canceled is closed when the daemon cancels the step.
type foundationStep struct {
	plan  func(sess *provisionersdk.Session, canceled <-chan struct{}) *sdkproto.PlanComplete
	apply func(sess *provisionersdk.Session, canceled <-chan struct{}) *sdkproto.ApplyComplete
}

// steppingBuild is a daemon that runs a foundation build whose provisioner
// is in its last step, and what the daemon sends to coderd for it.
type steppingBuild struct {
	daemon    *provisionerd.Server
	completed chan *proto.CompletedJob
	failed    chan *proto.FailedJob
	// updates gets a value for an update that arrives while it is read.
	updates chan struct{}
}

// startFoundationStep has a daemon run a foundation build with the action,
// and returns once the provisioner is in the build's last step.
func startFoundationStep(ctx context.Context, t *testing.T, action proto.FoundationBuildAction, step foundationStep) *steppingBuild {
	t.Helper()

	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	stepping := make(chan struct{})
	build := &steppingBuild{
		completed: make(chan *proto.CompletedJob, 1),
		failed:    make(chan *proto.FailedJob, 1),
		updates:   make(chan struct{}),
	}
	job := foundationJob(action)
	job.GetFoundationBuild().PlanFile = []byte("plan file")
	build.daemon = createProvisionerd(t, func(context.Context) (proto.DRPCProvisionerDaemonClient, error) {
		return createProvisionerDaemonClient(t, done, provisionerDaemonTestServer{
			acquireJobWithCancel: newAcquireOne(t, job).acquireWithCancel,
			updateJob: func(context.Context, *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
				select {
				case build.updates <- struct{}{}:
				default:
				}
				return &proto.UpdateJobResponse{}, nil
			},
			completeJob: func(_ context.Context, job *proto.CompletedJob) (*proto.Empty, error) {
				build.completed <- job
				return &proto.Empty{}, nil
			},
			failJob: func(_ context.Context, job *proto.FailedJob) (*proto.Empty, error) {
				build.failed <- job
				return &proto.Empty{}, nil
			},
		}), nil
	}, provisionerd.LocalProvisioners{
		"someprovisioner": createProvisionerClient(t, done, provisionerTestServer{
			init: func(*provisionersdk.Session, *provisionersdk.InitRequest, <-chan struct{}) *sdkproto.InitComplete {
				return &sdkproto.InitComplete{}
			},
			plan: func(sess *provisionersdk.Session, _ *sdkproto.PlanRequest, canceled <-chan struct{}) *sdkproto.PlanComplete {
				close(stepping)
				return step.plan(sess, canceled)
			},
			apply: func(sess *provisionersdk.Session, _ *sdkproto.ApplyRequest, canceled <-chan struct{}) *sdkproto.ApplyComplete {
				close(stepping)
				return step.apply(sess, canceled)
			},
		}),
	})

	testutil.TryReceive(ctx, t, stepping)
	return build
}

// failedFoundationBuild is the failure of the job of foundationJob.
func failedFoundationBuild(message string, build *proto.FailedJob_FoundationBuild) *proto.FailedJob {
	return &proto.FailedJob{
		JobId: "job",
		Error: message,
		Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: build},
	}
}

// A daemon that closes kills the Terraform of an Apply or a Destroy, and
// the build ends with what the provisioner returns for it. Every failure of
// a foundation build has the type of one.
func TestFoundationBuild_Close(t *testing.T) {
	t.Parallel()

	// The provisioner answers the kill with the state that Terraform wrote.
	for _, action := range []proto.FoundationBuildAction{
		proto.FoundationBuildAction_FOUNDATION_APPLY,
		proto.FoundationBuildAction_FOUNDATION_DESTROY,
	} {
		t.Run(action.String(), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			build := startFoundationStep(ctx, t, action, foundationStep{
				apply: func(sess *provisionersdk.Session, canceled <-chan struct{}) *sdkproto.ApplyComplete {
					select {
					case <-sess.Killed():
						return &sdkproto.ApplyComplete{Error: "killed", State: []byte("partial state")}
					case <-sess.Context().Done():
						return &sdkproto.ApplyComplete{Error: "the session ended"}
					}
				},
			})

			require.NoError(t, build.daemon.Close())
			requireProto(t, failedFoundationBuild("killed", &proto.FailedJob_FoundationBuild{
				State:           []byte("partial state"),
				TerraformKilled: true,
			}), testutil.TryReceive(ctx, t, build.failed))
		})
	}

	// The provisioner does not answer the kill. The daemon fails the build
	// itself, with the mark that Terraform was killed and no state.
	t.Run("KillNotAnswered", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		build := startFoundationStep(ctx, t, proto.FoundationBuildAction_FOUNDATION_APPLY, foundationStep{
			apply: func(sess *provisionersdk.Session, _ <-chan struct{}) *sdkproto.ApplyComplete {
				<-sess.Context().Done()
				return &sdkproto.ApplyComplete{}
			},
		})

		require.NoError(t, build.daemon.Close())
		requireProto(t, failedFoundationBuild("provisioner daemon was shutdown gracefully", &proto.FailedJob_FoundationBuild{
			TerraformKilled: true,
		}), testutil.TryReceive(ctx, t, build.failed))
	})

	// A Plan is failed as any other job is: nothing is killed for it.
	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		killed := make(chan struct{})
		build := startFoundationStep(ctx, t, proto.FoundationBuildAction_FOUNDATION_PLAN, foundationStep{
			plan: func(sess *provisionersdk.Session, _ <-chan struct{}) *sdkproto.PlanComplete {
				select {
				case <-sess.Killed():
					close(killed)
				case <-sess.Context().Done():
				}
				return &sdkproto.PlanComplete{}
			},
		})

		require.NoError(t, build.daemon.Close())
		requireProto(t, failedFoundationBuild("provisioner daemon was shutdown gracefully", &proto.FailedJob_FoundationBuild{}),
			testutil.TryReceive(ctx, t, build.failed))
		select {
		case <-killed:
			require.Fail(t, "the provisioner was asked to kill the Plan")
		default:
		}
	})
}

// A shutdown of the daemon that cancels its active job waits for an Apply
// and for a Destroy of a foundation, and cancels neither. It cancels a Plan.
func TestFoundationBuild_Shutdown(t *testing.T) {
	t.Parallel()

	// canceledContext makes Shutdown return once it has begun.
	canceledContext := func() context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}

	for action, name := range map[proto.FoundationBuildAction]string{
		proto.FoundationBuildAction_FOUNDATION_APPLY:   "apply",
		proto.FoundationBuildAction_FOUNDATION_DESTROY: "destroy",
	} {
		t.Run(action.String(), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			finish := make(chan struct{})
			build := startFoundationStep(ctx, t, action, foundationStep{
				apply: func(_ *provisionersdk.Session, canceled <-chan struct{}) *sdkproto.ApplyComplete {
					select {
					case <-canceled:
						return &sdkproto.ApplyComplete{Error: "canceled"}
					case <-finish:
						return &sdkproto.ApplyComplete{State: []byte("new state")}
					}
				},
			})

			require.ErrorIs(t, build.daemon.Shutdown(canceledContext(), true), context.Canceled)
			// The daemon names the build that the shutdown waits for.
			job, waits := build.daemon.ShutdownJob()
			require.True(t, waits)
			require.Equal(t, runner.ShutdownJob{
				JobID:             "job",
				FoundationName:    "network",
				FoundationBuildID: "build",
				Action:            name,
			}, job)
			// A cancel would have reached the provisioner by the time the
			// daemon has sent two more updates.
			testutil.TryReceive(ctx, t, build.updates)
			testutil.TryReceive(ctx, t, build.updates)
			close(finish)

			completed := testutil.TryReceive(ctx, t, build.completed)
			require.Equal(t, []byte("new state"), completed.GetFoundationBuild().GetState())
			require.NoError(t, build.daemon.Shutdown(ctx, true))
			require.False(t, build.daemon.ShutdownWaitsForJob())
		})
	}

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		build := startFoundationStep(ctx, t, proto.FoundationBuildAction_FOUNDATION_PLAN, foundationStep{
			plan: func(sess *provisionersdk.Session, canceled <-chan struct{}) *sdkproto.PlanComplete {
				select {
				case <-canceled:
					return &sdkproto.PlanComplete{Error: "canceled"}
				case <-sess.Context().Done():
					return &sdkproto.PlanComplete{Error: "the session ended"}
				}
			},
		})

		require.False(t, build.daemon.ShutdownWaitsForJob())
		require.NoError(t, build.daemon.Shutdown(ctx, true))
		requireProto(t, failedFoundationBuild("canceled", &proto.FailedJob_FoundationBuild{}),
			testutil.TryReceive(ctx, t, build.failed))
	})
}

// Every Plan of a template gets the outputs of the foundation that the
// template is attached to, with the foundation's ID and name.
func TestFoundationOutputs(t *testing.T) {
	t.Parallel()

	outputs := []*sdkproto.FoundationOutput{
		{Name: "cidr", Type: []byte(`"string"`), Value: []byte(`"10.0.0.0/16"`)},
		{Name: "token", Type: []byte(`"string"`), Value: []byte(`"secret"`), Sensitive: true},
	}
	metadata := func() *sdkproto.Metadata {
		return &sdkproto.Metadata{FoundationId: "foundation", FoundationName: "network"}
	}

	for _, tc := range []struct {
		name    string
		jobType func(job *proto.AcquiredJob)
		// plans is the number of Plans that the job runs.
		plans int
	}{
		{
			name: "WorkspaceBuild",
			jobType: func(job *proto.AcquiredJob) {
				job.Type = &proto.AcquiredJob_WorkspaceBuild_{WorkspaceBuild: &proto.AcquiredJob_WorkspaceBuild{
					Metadata:          metadata(),
					FoundationOutputs: outputs,
				}}
			},
			plans: 1,
		},
		{
			name: "TemplateImport",
			jobType: func(job *proto.AcquiredJob) {
				job.Type = &proto.AcquiredJob_TemplateImport_{TemplateImport: &proto.AcquiredJob_TemplateImport{
					Metadata:          metadata(),
					FoundationOutputs: outputs,
				}}
			},
			// One for a start and one for a stop.
			plans: 2,
		},
		{
			name: "TemplateDryRun",
			jobType: func(job *proto.AcquiredJob) {
				job.Type = &proto.AcquiredJob_TemplateDryRun_{TemplateDryRun: &proto.AcquiredJob_TemplateDryRun{
					Metadata:          metadata(),
					FoundationOutputs: outputs,
				}}
			},
			plans: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			job := &proto.AcquiredJob{
				JobId:                 "job",
				Provisioner:           "someprovisioner",
				TemplateSourceArchive: testutil.CreateTar(t, map[string]string{"main.tf": ""}),
			}
			tc.jobType(job)
			var (
				mu    sync.Mutex
				plans []*sdkproto.PlanRequest
			)
			provisioner := provisionerTestServer{
				init: func(*provisionersdk.Session, *provisionersdk.InitRequest, <-chan struct{}) *sdkproto.InitComplete {
					return &sdkproto.InitComplete{}
				},
				parse: func(*provisionersdk.Session, *sdkproto.ParseRequest, <-chan struct{}) *sdkproto.ParseComplete {
					return &sdkproto.ParseComplete{}
				},
				plan: func(_ *provisionersdk.Session, r *sdkproto.PlanRequest, _ <-chan struct{}) *sdkproto.PlanComplete {
					mu.Lock()
					defer mu.Unlock()
					plans = append(plans, r)
					return &sdkproto.PlanComplete{}
				},
				apply: func(*provisionersdk.Session, *sdkproto.ApplyRequest, <-chan struct{}) *sdkproto.ApplyComplete {
					return &sdkproto.ApplyComplete{}
				},
				graph: func(*provisionersdk.Session, *sdkproto.GraphRequest, <-chan struct{}) *sdkproto.GraphComplete {
					return &sdkproto.GraphComplete{}
				},
			}

			run := runFoundationJob(t, job, provisionerd.LocalProvisioners{
				"someprovisioner": createProvisionerClient(t, make(chan struct{}), provisioner),
			}, nil)

			require.Nil(t, run.failed, run.failed.GetError())
			mu.Lock()
			defer mu.Unlock()
			require.Len(t, plans, tc.plans)
			for _, plan := range plans {
				requireProto(t,
					&sdkproto.PlanRequest{FoundationOutputs: outputs},
					&sdkproto.PlanRequest{FoundationOutputs: plan.GetFoundationOutputs()},
				)
				require.Equal(t, "foundation", plan.GetMetadata().GetFoundationId())
				require.Equal(t, "network", plan.GetMetadata().GetFoundationName())
			}
		})
	}
}
