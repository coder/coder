package runner

import (
	"context"
	"crypto/sha256"
	"time"

	protobuf "google.golang.org/protobuf/proto"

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
