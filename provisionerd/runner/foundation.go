package runner

import (
	"context"
	"crypto/sha256"
	"time"

	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// The stages of a foundation build in its log.
const (
	stagePlanFoundation    = "Planning foundation"
	stageApplyFoundation   = "Applying foundation"
	stageDestroyFoundation = "Destroying foundation"
)

// isFoundationRun reports whether the job is an Apply or a Destroy of a
// foundation: a build in which Terraform writes the state.
func (r *Runner) isFoundationRun() bool {
	build := r.job.GetFoundationBuild()
	return build != nil && build.GetAction() != proto.FoundationBuildAction_FOUNDATION_PLAN
}

// OutlastsShutdown reports whether a shutdown of the daemon waits for the
// job and does not cancel it. That holds for an Apply and for a Destroy of a
// foundation, and for no other job.
func (r *Runner) OutlastsShutdown() bool {
	return r.isFoundationRun()
}

// ShutdownJob identifies a job that outlasts a shutdown of its daemon.
type ShutdownJob struct {
	JobID             string
	FoundationName    string
	FoundationBuildID string
	// Action is "apply" or "destroy".
	Action string
}

// ShutdownJob returns what identifies the job, and whether the job
// OutlastsShutdown.
func (r *Runner) ShutdownJob() (ShutdownJob, bool) {
	if !r.OutlastsShutdown() {
		return ShutdownJob{}, false
	}
	build := r.job.GetFoundationBuild()
	action := "apply"
	if build.GetAction() == proto.FoundationBuildAction_FOUNDATION_DESTROY {
		action = "destroy"
	}
	return ShutdownJob{
		JobID:             r.job.GetJobId(),
		FoundationName:    build.GetMetadata().GetFoundationName(),
		FoundationBuildID: build.GetFoundationBuildId(),
		Action:            action,
	}, true
}

// HasResult reports whether the job has ended, with a result that coderd
// may not have yet.
func (r *Runner) HasResult() bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.failedJob != nil || r.completedJob != nil
}

// DeliveryEnd ends the delivery of the result of a foundation Apply or
// Destroy that a closing daemon holds.
type DeliveryEnd interface {
	// DeliveryBegins is called when the delivery begins. The delivery
	// ends early when the context is done, but not within its first
	// minimum: a context that is done within it ends the delivery when it
	// has passed. See Runner.KillAndDeliver. stop releases the context.
	DeliveryBegins() (ctx context.Context, stop context.CancelFunc)
}

// ErrResultDropped is the error of a foundation build that ended with a
// result that coderd does not have.
var ErrResultDropped = xerrors.New("the result of the foundation build is dropped, with the state that Terraform wrote")

// dropResultLocked ends a foundation build whose result coderd does not
// have. The caller holds r.mutex.
func (r *Runner) dropResultLocked(ctx context.Context) {
	r.logger.Warn(ctx, "coderd does not have the result of the foundation build, dropping it with the state that Terraform wrote")
	r.okToSend = false
	r.stop()
	close(r.done)
}

// KillAndDeliver ends an Apply or a Destroy of a foundation for a daemon
// that closes. It reports whether the build has a result, and whether
// coderd has that result.
//
// A build with no result is killed: the provisioner is asked to kill
// Terraform and has killTimeout to return the result, which holds the state
// that Terraform wrote and the mark that Terraform was killed. A result that
// exists, from the kill or from before it, has deliveryTimeout to reach
// coderd, and end, which may be nil, ends that time early, but not within
// its first deliveryMinimum. end is asked when that time begins. A result
// that coderd does not have then is dropped.
//
// For every other job, for a build that has ended, and for a kill that the
// provisioner does not answer in time, it does nothing more and reports
// false twice.
func (r *Runner) KillAndDeliver(end DeliveryEnd, killTimeout, deliveryMinimum, deliveryTimeout time.Duration) (hasResult, delivered bool) {
	if !r.isFoundationRun() {
		return false, false
	}
	ctx := context.Background()
	held := func() (ended, hasResult bool) {
		r.mutex.Lock()
		defer r.mutex.Unlock()
		return !r.okToSend, r.failedJob != nil || r.completedJob != nil
	}
	ended, hasResult := held()
	if ended {
		return false, false
	}
	if !hasResult {
		r.killOnce.Do(func() {
			r.logger.Info(ctx, "the daemon closes, asking the provisioner to kill what it runs")
			close(r.killed)
		})
		answer := time.NewTimer(killTimeout)
		defer answer.Stop()
		select {
		case <-r.resultSet:
		case <-answer.C:
			// The answer may have come with the end of the time.
			if _, hasResult = held(); !hasResult {
				job, _ := r.ShutdownJob()
				r.logger.Warn(ctx, "the provisioner did not answer the kill in time, the daemon fails the foundation build without the state that Terraform wrote",
					slog.F("foundation", job.FoundationName),
					slog.F("action", job.Action),
					slog.F("timeout", killTimeout),
				)
				return false, false
			}
		}
	}

	endDelivery := context.Background()
	if end != nil {
		var stop context.CancelFunc
		endDelivery, stop = end.DeliveryBegins()
		defer stop()
	}
	delivery := time.NewTimer(deliveryTimeout)
	defer delivery.Stop()
	// Within the minimum only coderd's answer ends the delivery. An end
	// that came meanwhile is taken when the minimum has passed.
	minimum := time.NewTimer(deliveryMinimum)
	defer minimum.Stop()
	minimumPassed := minimum.C
	var endTaken <-chan struct{}
wait:
	for {
		select {
		case <-r.done:
			break wait
		case <-delivery.C:
			break wait
		case <-minimumPassed:
			minimumPassed, endTaken = nil, endDelivery.Done()
		case <-endTaken:
			break wait
		}
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if !r.okToSend {
		// coderd has the result, or refused it.
		return true, true
	}
	r.dropResultLocked(ctx)
	return true, false
}

// runFoundationBuild runs the Plan, the Apply or the Destroy of a
// foundation. Every failure it returns has the type of a foundation build,
// and no result it returns is larger than the connection to coderd carries.
func (r *Runner) runFoundationBuild(ctx context.Context) (*proto.CompletedJob, *proto.FailedJob) {
	ctx, span := r.startTrace(ctx, tracing.FuncName())
	defer span.End()

	completedJob, failedJob := r.foundationBuild(ctx)
	if failedJob != nil {
		r.setFoundationBuildType(failedJob)
		if size := protobuf.Size(failedJob); size > drpcsdk.MaxProvisionerMessageSize {
			failedJob = r.foundationResultTooLarge(size, failedJob.GetFoundationBuild().GetTimings())
		}
		failedJob.GetFoundationBuild().TerraformKilled = r.terraformKilled()
		return nil, failedJob
	}
	if size := foundationResultSize(completedJob); size > drpcsdk.MaxProvisionerMessageSize {
		return nil, r.foundationResultTooLarge(size, completedJob.GetFoundationBuild().GetTimings())
	}
	return completedJob, nil
}

func (r *Runner) foundationBuild(ctx context.Context) (*proto.CompletedJob, *proto.FailedJob) {
	build := r.job.GetFoundationBuild()

	failedJob := r.configure(&sdkproto.Config{FoundationBuild: true})
	if failedJob != nil {
		return nil, failedJob
	}

	switch build.GetAction() {
	case proto.FoundationBuildAction_FOUNDATION_PLAN:
		return r.planFoundation(ctx, build)
	case proto.FoundationBuildAction_FOUNDATION_APPLY:
		return r.applyFoundation(ctx, build, stageApplyFoundation)
	case proto.FoundationBuildAction_FOUNDATION_DESTROY:
		return r.applyFoundation(ctx, build, stageDestroyFoundation)
	default:
		return nil, r.failedJobf("unknown foundation build action %q; ensure your provisioner daemon is up-to-date",
			build.GetAction().String())
	}
}

// planFoundation is Init, then Plan. The state travels with Init, and the
// module files that Init returns are part of the result.
func (r *Runner) planFoundation(ctx context.Context, build *proto.AcquiredJob_FoundationBuild) (*proto.CompletedJob, *proto.FailedJob) {
	initComplete, failedJob := r.init(ctx, false, r.job.GetTemplateSourceArchive(), nil, build.GetState())
	if failedJob != nil {
		return nil, failedJob
	}
	timings := initComplete.GetTimings()
	if initComplete.GetError() != "" {
		return nil, r.failedFoundationBuild(initComplete.GetError(), &proto.FailedJob_FoundationBuild{
			Timings: timings,
		})
	}

	r.queueStage(ctx, stagePlanFoundation)
	planComplete, failedJob := r.plan(ctx, stagePlanFoundation, &sdkproto.PlanRequest{
		Metadata: build.GetMetadata(),
	})
	if failedJob != nil {
		return nil, failedJob
	}
	timings = append(timings, planComplete.GetTimings()...)
	if planComplete.GetError() != "" {
		// A Plan that failed after its plan file was written holds the
		// rendering and the summary of that file.
		return nil, r.failedFoundationBuild(planComplete.GetError(), &proto.FailedJob_FoundationBuild{
			Timings:     timings,
			PlanDiff:    planComplete.GetFoundationPlanDiff(),
			PlanSummary: planComplete.GetFoundationPlanSummary(),
		})
	}

	return &proto.CompletedJob{
		JobId: r.job.JobId,
		Type: &proto.CompletedJob_FoundationBuild_{
			FoundationBuild: &proto.CompletedJob_FoundationBuild{
				PlanFile:    planComplete.GetFoundationPlanFile(),
				PlanSummary: planComplete.GetFoundationPlanSummary(),
				PlanDiff:    planComplete.GetFoundationPlanDiff(),
				Timings:     timings,
				ModuleFiles: initComplete.GetModuleFiles(),
			},
		},
	}, nil
}

// applyFoundation is Init, then Apply, for an Apply and for a Destroy. Init
// gets the state and the module archive of the Plan, and Apply gets the
// plan file.
func (r *Runner) applyFoundation(ctx context.Context, build *proto.AcquiredJob_FoundationBuild, stage string) (*proto.CompletedJob, *proto.FailedJob) {
	var planModuleFiles []byte
	if build.GetPlanModuleFilesId() != "" {
		var err error
		planModuleFiles, err = r.fileDownloader.DownloadFile(ctx, &proto.FileRequest{
			FileId:     build.GetPlanModuleFilesId(),
			UploadType: sdkproto.DataUploadType_UPLOAD_TYPE_MODULE_FILES,
		})
		if err != nil {
			return nil, r.failedJobf("download the module files of the plan: %s", err)
		}
	}

	initComplete, failedJob := r.init(ctx, true, r.job.GetTemplateSourceArchive(), planModuleFiles, build.GetState())
	if failedJob != nil {
		return nil, failedJob
	}
	timings := initComplete.GetTimings()
	if initComplete.GetError() != "" {
		return nil, r.failedFoundationBuild(initComplete.GetError(), &proto.FailedJob_FoundationBuild{
			Timings: timings,
		})
	}

	r.queueStage(ctx, stage)
	applyComplete, failedJob := r.apply(ctx, stage, &sdkproto.ApplyRequest{
		Metadata:           build.GetMetadata(),
		FoundationPlanFile: build.GetPlanFile(),
	})
	if failedJob != nil {
		return nil, failedJob
	}
	timings = append(timings, applyComplete.GetTimings()...)
	if applyComplete.GetError() != "" {
		// The provisioner returns the state once the apply step started.
		return nil, r.failedFoundationBuild(applyComplete.GetError(), &proto.FailedJob_FoundationBuild{
			State:   applyComplete.GetState(),
			Timings: timings,
		})
	}

	result := &proto.CompletedJob_FoundationBuild{
		State:   applyComplete.GetState(),
		Timings: timings,
	}
	if build.GetAction() == proto.FoundationBuildAction_FOUNDATION_APPLY {
		result.Outputs = applyComplete.GetFoundationOutputs()
	}
	return &proto.CompletedJob{
		JobId: r.job.JobId,
		Type:  &proto.CompletedJob_FoundationBuild_{FoundationBuild: result},
	}, nil
}

// queueStage logs that a stage of the build starts.
func (r *Runner) queueStage(ctx context.Context, stage string) {
	r.queueLog(ctx, &proto.Log{
		Source:    proto.LogSource_PROVISIONER_DAEMON,
		Level:     sdkproto.LogLevel_INFO,
		Stage:     stage,
		CreatedAt: time.Now().UnixMilli(),
	})
}

// failedFoundationBuild returns the failure of a foundation build with what
// the build left behind.
func (r *Runner) failedFoundationBuild(message string, left *proto.FailedJob_FoundationBuild) *proto.FailedJob {
	return &proto.FailedJob{
		JobId: r.job.JobId,
		Error: message,
		Type:  &proto.FailedJob_FoundationBuild_{FoundationBuild: left},
	}
}

// setFoundationBuildType gives the failure of a foundation build the type
// of one, unless it has it.
func (r *Runner) setFoundationBuildType(failedJob *proto.FailedJob) {
	if r.job.GetFoundationBuild() == nil || failedJob.GetFoundationBuild() != nil {
		return
	}
	failedJob.Type = &proto.FailedJob_FoundationBuild_{
		FoundationBuild: &proto.FailedJob_FoundationBuild{},
	}
}

// foundationResultTooLarge is the failure of a foundation build whose
// result is larger than the connection to coderd carries. It holds no
// state.
func (r *Runner) foundationResultTooLarge(size int, timings []*sdkproto.Timing) *proto.FailedJob {
	failedJob := r.failedJobf("result is %d bytes, above the %d byte message limit", size, drpcsdk.MaxProvisionerMessageSize)
	failedJob.GetFoundationBuild().Timings = timings
	return failedJob
}

// foundationResultSize returns the size of the result as it is sent. A
// module archive that makes the result too large is uploaded first, and the
// result then holds its hash.
func foundationResultSize(completedJob *proto.CompletedJob) int {
	size := protobuf.Size(completedJob)
	build := completedJob.GetFoundationBuild()
	if size <= drpcsdk.MaxProvisionerMessageSize || len(build.GetModuleFiles()) == 0 {
		return size
	}
	moduleFiles := build.ModuleFiles
	build.ModuleFiles, build.ModuleFilesHash = nil, make([]byte, sha256.Size)
	size = protobuf.Size(completedJob)
	build.ModuleFiles, build.ModuleFilesHash = moduleFiles, nil
	return size
}

// foundationOutputs returns the outputs of the foundation that the template
// of the job is attached to. A foundation build has none.
func (r *Runner) foundationOutputs() []*sdkproto.FoundationOutput {
	switch job := r.job.Type.(type) {
	case *proto.AcquiredJob_WorkspaceBuild_:
		return job.WorkspaceBuild.GetFoundationOutputs()
	case *proto.AcquiredJob_TemplateImport_:
		return job.TemplateImport.GetFoundationOutputs()
	case *proto.AcquiredJob_TemplateDryRun_:
		return job.TemplateDryRun.GetFoundationOutputs()
	default:
		return nil
	}
}
