package provisionerdserver

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"
	"storj.io/drpc/drpcerr"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// The errors of the job of a foundation build that coderd fails when it
// stores the build's result.
const (
	// foundationBuildNoError is for a build that its provisioner failed
	// with no error.
	foundationBuildNoError = "The provisioner failed the build and gave no error."
	// foundationPlanNoPlanFile is for a Plan that its provisioner completed
	// with no plan file.
	foundationPlanNoPlanFile = "The provisioner returned no plan file."
	// foundationPlanNoModuleFiles is for a Plan that its provisioner
	// completed with the hash of a module archive that is not stored.
	foundationPlanNoModuleFiles = "The provisioner returned a module archive that is not stored."
	// foundationPlanNoSummary is for a Plan that its provisioner completed
	// with a plan file and no summary of it.
	foundationPlanNoSummary = "The provisioner returned no summary of the plan."
)

// acquireFoundationBuild returns the foundation build of the job as a
// provisioner daemon is handed it. The pick-up runs under the lock on the
// foundation's row: it reads the state and the plan file and records the
// build whose state was read. An error that foundations.PickUpRefusal knows
// is a build that is not handed out. The error is errFoundationBuildEnded
// for a build whose job is completed.
func (s *server) acquireFoundationBuild(ctx context.Context, job database.ProvisionerJob) (*proto.AcquiredJob_FoundationBuild, error) {
	var input FoundationBuildJob
	if err := json.Unmarshal(job.Input, &input); err != nil {
		return nil, xerrors.Errorf("unmarshal job input %q: %w", job.Input, err)
	}
	build, err := s.Database.GetFoundationBuildByID(ctx, input.FoundationBuildID)
	if err != nil {
		return nil, xerrors.Errorf("get foundation build: %w", err)
	}
	if build.JobID != job.ID {
		return nil, xerrors.Errorf("job %s is not the job of foundation build %s", job.ID, build.ID)
	}
	action, err := convertFoundationBuildAction(build.Action)
	if err != nil {
		return nil, err
	}
	foundation, err := s.Database.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		return nil, xerrors.Errorf("get foundation: %w", err)
	}
	if foundation.Deleted {
		return nil, foundations.ErrFoundationDeleted
	}

	var (
		pickUp foundations.PickUp
		// lockHeld is true once the foundation's row is locked.
		lockHeld bool
	)
	err = foundations.WithLock(ctx, s.Database, s.Authorizer, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
		lockHeld = true
		var err error
		pickUp, err = locked.PickUp(ctx, build, s.timeNow())
		return err
	})
	if err != nil {
		if !lockHeld && isFoundationGone(err) {
			return nil, foundations.ErrFoundationDeleted
		}
		return nil, err
	}
	if pickUp.Ended {
		return nil, errFoundationBuildEnded
	}

	metadata := &sdkproto.Metadata{
		CoderUrl:       s.AccessURL.String(),
		FoundationId:   foundation.ID.String(),
		FoundationName: foundation.Name,
	}
	destroyPlan := build.PlanMode.Valid && build.PlanMode.FoundationPlanMode == database.FoundationPlanModeDestroy
	if destroyPlan || build.Action == database.FoundationBuildActionDestroy {
		metadata.WorkspaceTransition = sdkproto.WorkspaceTransition_DESTROY
	}
	planModuleFilesID := ""
	if pickUp.PlanModuleFilesID.Valid {
		planModuleFilesID = pickUp.PlanModuleFilesID.UUID.String()
	}
	return &proto.AcquiredJob_FoundationBuild{
		FoundationBuildId: build.ID.String(),
		Action:            action,
		State:             pickUp.State,
		Metadata:          metadata,
		PlanFile:          pickUp.PlanFile,
		PlanModuleFilesId: planModuleFilesID,
	}, nil
}

func convertFoundationBuildAction(action database.FoundationBuildAction) (proto.FoundationBuildAction, error) {
	switch action {
	case database.FoundationBuildActionPlan:
		return proto.FoundationBuildAction_FOUNDATION_PLAN, nil
	case database.FoundationBuildActionApply:
		return proto.FoundationBuildAction_FOUNDATION_APPLY, nil
	case database.FoundationBuildActionDestroy:
		return proto.FoundationBuildAction_FOUNDATION_DESTROY, nil
	default:
		return 0, xerrors.Errorf("unknown foundation build action %q", action)
	}
}

// errFoundationBuildJobCompleted is the answer of the stores of a foundation
// build's result for a job that is completed: the result arrived before, or
// coderd ended the build.
var errFoundationBuildJobCompleted = xerrors.New("foundation build job is completed")

// foundationResultRepeated answers the result of a foundation build whose
// job is completed. Nothing is stored, and the daemon is answered as for a
// result that was stored.
func (s *server) foundationResultRepeated(ctx context.Context, jobID uuid.UUID) (*proto.Empty, error) {
	data, err := json.Marshal(provisionersdk.ProvisionerJobLogsNotifyMessage{EndOfLogs: true})
	if err != nil {
		return nil, xerrors.Errorf("marshal job log: %w", err)
	}
	err = s.Pubsub.Publish(provisionersdk.ProvisionerJobLogsNotifyChannel(jobID), data)
	if err != nil {
		s.Logger.Error(ctx, "failed to publish end of job logs", slog.F("job_id", jobID), slog.Error(err))
		return nil, xerrors.Errorf("publish end of job logs: %w", err)
	}
	s.jobFinished(jobID)
	return &proto.Empty{}, nil
}

// refuseResult gives the answer to a job's result the error code
// proto.ErrCodeResultRefused: the same result gets the same answer however
// often it is sent.
func refuseResult(err error) error {
	return drpcerr.WithCode(err, proto.ErrCodeResultRefused)
}

// refuseResultOfMissingJob is refuseResult for the error of a read of the
// result's job that found no job. Any other error is returned as it is.
func refuseResultOfMissingJob(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return refuseResult(err)
	}
	return err
}

// foundationBuildOfJob returns the foundation build that the job runs. The
// result of a foundation build for a job of another type is refused with
// refuseResult.
func (s *server) foundationBuildOfJob(ctx context.Context, job database.ProvisionerJob) (database.FoundationBuild, error) {
	if job.Type != database.ProvisionerJobTypeFoundationBuild {
		return database.FoundationBuild{}, refuseResult(xerrors.Errorf("job %s is a %s job, not a foundation build", job.ID, job.Type))
	}
	build, err := s.Database.GetFoundationBuildByJobID(ctx, job.ID)
	if err != nil {
		return database.FoundationBuild{}, xerrors.Errorf("get foundation build of job %s: %w", job.ID, err)
	}
	return build, nil
}

// completeFoundationBuildJob stores the result of a foundation build that
// its provisioner daemon completed, and completes the job. What is stored
// goes by the build's action. The error is errFoundationBuildJobCompleted
// for a job that is completed.
func (s *server) completeFoundationBuildJob(ctx context.Context, job database.ProvisionerJob, completed *proto.CompletedJob_FoundationBuild) error {
	build, err := s.foundationBuildOfJob(ctx, job)
	if err != nil {
		return err
	}
	switch build.Action {
	case database.FoundationBuildActionPlan:
		if job.CompletedAt.Valid {
			return errFoundationBuildJobCompleted
		}
		return s.completeFoundationPlan(ctx, job, build, completed)
	case database.FoundationBuildActionApply, database.FoundationBuildActionDestroy:
		return s.finishFoundationRun(ctx, job.ID, build, foundationRunResult{
			completed:       true,
			state:           completed.GetState(),
			outputs:         completed.GetOutputs(),
			timings:         completed.GetTimings(),
			killReported:    true,
			terraformKilled: false,
			jobError:        sql.NullString{},
			jobErrorCode:    sql.NullString{},
		})
	default:
		return xerrors.Errorf("unhandled foundation build action %q", build.Action)
	}
}

// failFoundationBuildJob stores the result of a foundation build that its
// provisioner daemon failed, and completes the job with the error and the
// error code that the job holds. failed is nil for a failure that has no
// type. The error code is that of a build whose Terraform was killed when
// the result says so, and only then: a failure that names that code as its
// error code is stored with none. What is stored goes by the build's action.
// The error is errFoundationBuildJobCompleted for a job that is completed.
func (s *server) failFoundationBuildJob(ctx context.Context, job database.ProvisionerJob, failed *proto.FailedJob_FoundationBuild) error {
	build, err := s.foundationBuildOfJob(ctx, job)
	if err != nil {
		return err
	}
	jobError := cleanFoundationJobText(job.Error)
	job.ErrorCode = cleanFoundationJobText(job.ErrorCode)
	if !jobError.Valid {
		jobError = sql.NullString{String: foundationBuildNoError, Valid: true}
	}
	jobErrorCode := job.ErrorCode
	if jobErrorCode.String == foundations.JobErrorCodeTerraformKilled {
		jobErrorCode = sql.NullString{}
	}
	if failed.GetTerraformKilled() {
		jobErrorCode = sql.NullString{String: foundations.JobErrorCodeTerraformKilled, Valid: true}
	}
	switch build.Action {
	case database.FoundationBuildActionPlan:
		return s.finishFoundationPlan(ctx, job.ID, build, foundationPlanResult{
			planFile:      nil,
			moduleFilesID: uuid.NullUUID{},
			summary:       failed.GetPlanSummary(),
			diff:          failed.GetPlanDiff(),
			timings:       nil,
			jobError:      jobError,
			jobErrorCode:  jobErrorCode,
		})
	case database.FoundationBuildActionApply, database.FoundationBuildActionDestroy:
		return s.finishFoundationRun(ctx, job.ID, build, foundationRunResult{
			completed:       false,
			state:           failed.GetState(),
			outputs:         nil,
			timings:         nil,
			killReported:    failed != nil,
			terraformKilled: failed.GetTerraformKilled(),
			jobError:        jobError,
			jobErrorCode:    jobErrorCode,
		})
	default:
		return xerrors.Errorf("unhandled foundation build action %q", build.Action)
	}
}

// foundationPlanResult is what a Plan returned, and the error that its job
// ends with.
type foundationPlanResult struct {
	planFile      []byte
	moduleFilesID uuid.NullUUID
	summary       *sdkproto.FoundationPlanSummary
	diff          string
	timings       []*sdkproto.Timing
	jobError      sql.NullString
	jobErrorCode  sql.NullString
}

// completeFoundationPlan stores the result of a Plan that its provisioner
// daemon completed. A Plan with no plan file is stored as failed, and so is
// one with no summary. A summary that lists nothing is a summary.
func (s *server) completeFoundationPlan(ctx context.Context, job database.ProvisionerJob, build database.FoundationBuild, completed *proto.CompletedJob_FoundationBuild) error {
	result := foundationPlanResult{
		planFile:      completed.GetPlanFile(),
		moduleFilesID: uuid.NullUUID{},
		summary:       completed.GetPlanSummary(),
		diff:          completed.GetPlanDiff(),
		timings:       completed.GetTimings(),
		jobError:      sql.NullString{},
		jobErrorCode:  sql.NullString{},
	}
	if len(result.planFile) == 0 {
		result.jobError = sql.NullString{String: foundationPlanNoPlanFile, Valid: true}
		return s.finishFoundationPlan(ctx, job.ID, build, result)
	}
	if result.summary == nil {
		result.jobError = sql.NullString{String: foundationPlanNoSummary, Valid: true}
		return s.finishFoundationPlan(ctx, job.ID, build, result)
	}
	moduleFilesID, stored, err := s.foundationPlanModuleFiles(ctx, completed)
	if err != nil {
		return err
	}
	if !stored {
		result.jobError = sql.NullString{String: foundationPlanNoModuleFiles, Valid: true}
	}
	result.moduleFilesID = moduleFilesID
	return s.finishFoundationPlan(ctx, job.ID, build, result)
}

// foundationPlanModuleFiles returns the ID of the file that holds the module
// archive of a Plan: the archive in the result, stored as a template
// import's is, or the stored file with the hash in the result. The ID is not
// valid when the result has neither. It reports false when the hash names
// no stored file.
func (s *server) foundationPlanModuleFiles(ctx context.Context, completed *proto.CompletedJob_FoundationBuild) (uuid.NullUUID, bool, error) {
	if moduleFiles := completed.GetModuleFiles(); len(moduleFiles) > 0 {
		id, err := s.ensureModuleFiles(ctx, moduleFiles)
		if err != nil {
			return uuid.NullUUID{}, false, err
		}
		return uuid.NullUUID{UUID: id, Valid: true}, true, nil
	}
	hash := completed.GetModuleFilesHash()
	if len(hash) == 0 {
		return uuid.NullUUID{}, true, nil
	}
	file, err := s.Database.GetFileByHashAndCreator(ctx, database.GetFileByHashAndCreatorParams{
		Hash:      hex.EncodeToString(hash),
		CreatedBy: uuid.Nil,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return uuid.NullUUID{}, false, nil
		}
		return uuid.NullUUID{}, false, xerrors.Errorf("get module files by hash: %w", err)
	}
	return uuid.NullUUID{UUID: file.ID, Valid: true}, true, nil
}

// cleanFoundationJobText returns a text of a failure as a job stores it:
// cleaned with foundations.CleanText. A text that is empty then is not
// valid.
func cleanFoundationJobText(text sql.NullString) sql.NullString {
	cleaned := foundations.CleanText(text.String)
	return sql.NullString{String: cleaned, Valid: text.Valid && cleaned != ""}
}

// foundationJobTimings returns the timings of a foundation build as its job
// stores them: those of provisionerJobTimings, with their texts cleaned with
// foundations.CleanText.
func foundationJobTimings(ctx context.Context, logger slog.Logger, jobID uuid.UUID, timings []*sdkproto.Timing) database.InsertProvisionerJobTimingsParams {
	params := provisionerJobTimings(ctx, logger, jobID, timings)
	for i := range params.Source {
		params.Source[i] = foundations.CleanText(params.Source[i])
		params.Action[i] = foundations.CleanText(params.Action[i])
		params.Resource[i] = foundations.CleanText(params.Resource[i])
	}
	return params
}

// finishFoundationPlan stores what a Plan returned and completes its job, in
// one transaction under a lock on the job's row. The plan file and the
// module archive are stored for a Plan that succeeded. The error is
// errFoundationBuildJobCompleted for a job that is completed.
func (s *server) finishFoundationPlan(ctx context.Context, jobID uuid.UUID, build database.FoundationBuild, result foundationPlanResult) error {
	summary := pqtype.NullRawMessage{}
	if result.summary != nil {
		raw, err := foundations.EncodePlanSummary(foundations.PlanSummaryFromProto(result.summary))
		if err != nil {
			return err
		}
		summary = pqtype.NullRawMessage{RawMessage: raw, Valid: true}
	}
	diff := foundations.CleanPlanDiff(result.diff)

	return s.Database.InTx(func(tx database.Store) error {
		job, err := tx.GetProvisionerJobByIDWithLock(ctx, jobID)
		if err != nil {
			return xerrors.Errorf("lock job %s: %w", jobID, err)
		}
		if job.CompletedAt.Valid {
			return errFoundationBuildJobCompleted
		}
		planFile, moduleFilesID := result.planFile, result.moduleFilesID
		if result.jobError.Valid || job.CanceledAt.Valid {
			planFile, moduleFilesID = nil, uuid.NullUUID{}
		}

		now := s.timeNow()
		rows, err := tx.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
			PlanFile:      planFile,
			PlanFileKeyID: sql.NullString{},
			ModuleFilesID: moduleFilesID,
			PlanSummary:   summary,
			PlanDiff:      sql.NullString{String: diff, Valid: diff != ""},
			PlanDiffKeyID: sql.NullString{},
			UpdatedAt:     now,
			ID:            build.ID,
		})
		if err != nil {
			return xerrors.Errorf("store plan result of build %s: %w", build.ID, err)
		}
		if rows != 1 {
			s.Logger.Error(ctx, "plan result of a foundation build was not stored",
				slog.F("job_id", jobID),
				slog.F("foundation_build_id", build.ID),
				slog.F("rows", rows),
			)
			return xerrors.Errorf("store plan result of build %s: %d rows changed", build.ID, rows)
		}
		if len(result.timings) > 0 {
			logger := s.Logger.With(slog.F("job_id", jobID), slog.F("foundation_build_id", build.ID))
			_, err = tx.InsertProvisionerJobTimings(ctx, foundationJobTimings(ctx, logger, jobID, result.timings))
			if err != nil {
				return xerrors.Errorf("store timings of job %s: %w", jobID, err)
			}
		}
		err = tx.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          jobID,
			UpdatedAt:   now,
			CompletedAt: sql.NullTime{Time: now, Valid: true},
			Error:       result.jobError,
			ErrorCode:   result.jobErrorCode,
		})
		if err != nil {
			return xerrors.Errorf("complete job %s: %w", jobID, err)
		}
		return nil
	}, nil)
}

// foundationRunLogStage is the stage of the lines that coderd writes into
// the log of an Apply or a Destroy when it stores the build's result.
const foundationRunLogStage = "Storing the result"

// foundationRunResult is what an Apply or a Destroy returned, and the error
// that its provisioner daemon failed it with.
type foundationRunResult struct {
	// completed is true when the provisioner daemon completed the job, and
	// false when it failed the job.
	completed bool
	state     []byte
	outputs   []*sdkproto.FoundationOutput
	timings   []*sdkproto.Timing
	// killReported is true when the result says whether Terraform was
	// killed, and terraformKilled is what it says. A failure with no type
	// does not say.
	killReported    bool
	terraformKilled bool
	jobError        sql.NullString
	jobErrorCode    sql.NullString
}

// finishFoundationRun stores what an Apply or a Destroy returned and
// completes its job, in one transaction under the lock on the foundation's
// row and a lock on the job's row.
//
// The state is saved when it continues the state that the build read. An
// Apply that its provisioner daemon completed stores its outputs, unless a
// cancel was requested. A build that its daemon completed and whose state or
// outputs are refused ends failed, with the refusal as its job's error. Each
// refusal is a line in the build's log.
//
// The error is errFoundationBuildJobCompleted for a job that is completed.
// What foundations.StoreLateResult stores of the result is stored before
// that, and a state that it does not save is a line in the server's log.
// The result for a completed job of a deleted foundation is dropped.
func (s *server) finishFoundationRun(ctx context.Context, jobID uuid.UUID, build database.FoundationBuild, result foundationRunResult) error {
	foundation, err := s.Database.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		return xerrors.Errorf("get foundation %s: %w", build.FoundationID, err)
	}

	var (
		ended     database.ProvisionerJob
		refusals  []string
		logsAfter int64
		// late is true when the job was completed before this result, and
		// lateRefusal is why its state was not saved.
		late        bool
		lateRefusal string
	)
	err = foundations.WithLock(ctx, s.Database, s.Authorizer, foundation, policy.ActionApply, func(tx database.Store, locked *foundations.Locked) error {
		job, err := tx.GetProvisionerJobByIDWithLock(ctx, jobID)
		if err != nil {
			return xerrors.Errorf("lock job %s: %w", jobID, err)
		}
		if job.CompletedAt.Valid {
			late = true
			now := s.timeNow()
			stored, err := locked.StoreLateResult(ctx, build, foundations.LateResult{
				State:           result.state,
				KillReported:    result.killReported,
				TerraformKilled: result.terraformKilled,
			}, now)
			var notSaved foundations.LateStateNotSavedError
			if errors.As(err, &notSaved) {
				s.Logger.Error(ctx, "late result of a foundation build was not stored",
					slog.F("job_id", jobID),
					slog.F("foundation_build_id", build.ID),
					slog.F("rows", notSaved.Rows),
				)
			}
			if err != nil {
				return err
			}
			if !stored.Awaited {
				s.Logger.Info(ctx, "result for a completed foundation build is dropped",
					slog.F("job_id", jobID),
					slog.F("foundation_build_id", build.ID),
				)
			}
			if stored.StateRefusal != "" {
				lateRefusal = stored.StateRefusal
				// The log of an ended job holds one such line.
				written, err := foundationRunLogWritten(ctx, tx, jobID)
				if err != nil {
					return err
				}
				if !written {
					refusals = append(refusals, stored.StateRefusal)
					logsAfter, err = insertFoundationRunLogs(ctx, tx, jobID, now, refusals)
					if err != nil {
						return err
					}
				}
			}
			return nil
		}
		jobError := result.jobError

		// A build that its daemon completed returns a state. One that its
		// daemon failed returns a state when the apply step started.
		var state []byte
		if result.completed || len(result.state) > 0 {
			err := locked.CheckReturnedState(ctx, build, result.state)
			refusal, refused := foundations.ReturnedStateRefusal(err)
			switch {
			case err == nil:
				state = result.state
			case refused:
				refusals = append(refusals, refusal)
				if !jobError.Valid {
					jobError = sql.NullString{String: refusal, Valid: true}
				}
			default:
				return err
			}
		}

		var outputs []byte
		if build.Action == database.FoundationBuildActionApply && result.completed && !jobError.Valid && !job.CanceledAt.Valid {
			encoded, err := foundations.EncodeOutputs(result.outputs)
			refusal, refused := foundations.OutputsRefusal(err)
			switch {
			case err == nil:
				outputs = encoded
			case refused:
				refusals = append(refusals, refusal)
				jobError = sql.NullString{String: refusal, Valid: true}
			default:
				return err
			}
		}

		now := s.timeNow()
		if len(state) > 0 || len(outputs) > 0 {
			rows, err := tx.UpdateFoundationBuildStateAndOutputsByID(ctx, database.UpdateFoundationBuildStateAndOutputsByIDParams{
				ProvisionerState:      state,
				ProvisionerStateKeyID: sql.NullString{},
				Outputs:               outputs,
				OutputsKeyID:          sql.NullString{},
				UpdatedAt:             now,
				ID:                    build.ID,
			})
			if err != nil {
				return xerrors.Errorf("store result of build %s: %w", build.ID, err)
			}
			if rows != 1 {
				s.Logger.Error(ctx, "result of a foundation build was not stored",
					slog.F("job_id", jobID),
					slog.F("foundation_build_id", build.ID),
					slog.F("rows", rows),
				)
				return xerrors.Errorf("store result of build %s: %d rows changed", build.ID, rows)
			}
		}
		if len(result.timings) > 0 {
			logger := s.Logger.With(slog.F("job_id", jobID), slog.F("foundation_build_id", build.ID))
			_, err = tx.InsertProvisionerJobTimings(ctx, foundationJobTimings(ctx, logger, jobID, result.timings))
			if err != nil {
				return xerrors.Errorf("store timings of job %s: %w", jobID, err)
			}
		}
		if len(refusals) > 0 {
			logsAfter, err = insertFoundationRunLogs(ctx, tx, jobID, now, refusals)
			if err != nil {
				return err
			}
		}
		err = tx.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          jobID,
			UpdatedAt:   now,
			CompletedAt: sql.NullTime{Time: now, Valid: true},
			Error:       jobError,
			ErrorCode:   result.jobErrorCode,
		})
		if err != nil {
			return xerrors.Errorf("complete job %s: %w", jobID, err)
		}
		ended, err = tx.GetProvisionerJobByID(ctx, jobID)
		if err != nil {
			return xerrors.Errorf("get job %s: %w", jobID, err)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// WithLock finds no row of a foundation that is deleted. The
			// result for a job that is completed is dropped then.
			job, jobErr := s.Database.GetProvisionerJobByID(ctx, jobID)
			if jobErr != nil {
				return xerrors.Errorf("get job %s: %w", jobID, jobErr)
			}
			if job.CompletedAt.Valid {
				s.Logger.Warn(ctx, "late result of a foundation build is dropped: its foundation is deleted",
					slog.F("job_id", jobID),
					slog.F("foundation_build_id", build.ID),
				)
				return errFoundationBuildJobCompleted
			}
		}
		return err
	}

	if len(refusals) > 0 {
		s.publishFoundationRunLogs(ctx, jobID, logsAfter)
	}
	if lateRefusal != "" {
		s.Logger.Warn(ctx, "late state of a foundation build is refused",
			slog.F("job_id", jobID),
			slog.F("foundation_build_id", build.ID),
			slog.F("reason", lateRefusal),
		)
	}
	if late {
		return errFoundationBuildJobCompleted
	}
	s.foundationRunEnded(ctx, foundation, build, ended)
	return nil
}

// insertFoundationRunLogs writes one line for each refusal into the job's
// log, and returns the ID of the log before the first of them.
func insertFoundationRunLogs(ctx context.Context, tx database.Store, jobID uuid.UUID, now time.Time, refusals []string) (int64, error) {
	//nolint:exhaustruct // One entry per refusal is appended below.
	logs := database.InsertProvisionerJobLogsParams{JobID: jobID}
	for i, refusal := range refusals {
		// Each line gets its own time, so that the lines sort.
		logs.CreatedAt = append(logs.CreatedAt, now.Add(time.Duration(i)*time.Millisecond))
		logs.Source = append(logs.Source, database.LogSourceProvisionerDaemon)
		logs.Level = append(logs.Level, database.LogLevelError)
		logs.Stage = append(logs.Stage, foundationRunLogStage)
		logs.Output = append(logs.Output, refusal)
	}
	inserted, err := tx.InsertProvisionerJobLogs(ctx, logs)
	if err != nil {
		return 0, xerrors.Errorf("write log of job %s: %w", jobID, err)
	}
	return inserted[0].ID - 1, nil
}

// foundationRunLogWritten reports whether the job's log holds a line that
// insertFoundationRunLogs wrote for a state that was not saved: a line of
// its source and stage that starts with foundations.ReturnedStateRefusalStart.
func foundationRunLogWritten(ctx context.Context, tx database.Store, jobID uuid.UUID) (bool, error) {
	written, err := tx.HasProvisionerJobLogWithOutputPrefix(ctx, database.HasProvisionerJobLogWithOutputPrefixParams{
		JobID:        jobID,
		Source:       database.LogSourceProvisionerDaemon,
		Stage:        foundationRunLogStage,
		OutputPrefix: foundations.ReturnedStateRefusalStart,
	})
	if err != nil {
		return false, xerrors.Errorf("read log of job %s: %w", jobID, err)
	}
	return written, nil
}

// publishFoundationRunLogs tells the followers of the job's log that lines
// were written after the log with the given ID.
func (s *server) publishFoundationRunLogs(ctx context.Context, jobID uuid.UUID, after int64) {
	message, err := json.Marshal(provisionersdk.ProvisionerJobLogsNotifyMessage{CreatedAfter: after, EndOfLogs: false})
	if err != nil {
		s.Logger.Error(ctx, "marshal job log notification", slog.F("job_id", jobID), slog.Error(err))
		return
	}
	if err := s.Pubsub.Publish(provisionersdk.ProvisionerJobLogsNotifyChannel(jobID), message); err != nil {
		s.Logger.Warn(ctx, "publish job log notification", slog.F("job_id", jobID), slog.Error(err))
	}
}

// foundationBuildAuditFields are the additional fields of the audit entry of
// an Apply or a Destroy.
type foundationBuildAuditFields struct {
	FoundationID   uuid.UUID `json:"foundation_id"`
	FoundationName string    `json:"foundation_name"`
	BuildNumber    int32     `json:"build_number"`
}

// foundationRunAuditAction is the action of the audit entry of an Apply or a
// Destroy.
func foundationRunAuditAction(action database.FoundationBuildAction) database.AuditAction {
	if action == database.FoundationBuildActionDestroy {
		return database.AuditActionDelete
	}
	return database.AuditActionWrite
}

// foundationRunEnded is called when the result of its provisioner daemon
// completed the job of an Apply or a Destroy. job is the job as it ended. It
// writes the build's audit entry, and notifies of a job that did not
// succeed.
func (s *server) foundationRunEnded(ctx context.Context, foundation database.Foundation, build database.FoundationBuild, job database.ProvisionerJob) {
	status := http.StatusOK
	if job.JobStatus != database.ProvisionerJobStatusSucceeded {
		status = http.StatusInternalServerError
	}
	fields, err := json.Marshal(foundationBuildAuditFields{
		FoundationID:   foundation.ID,
		FoundationName: foundation.Name,
		BuildNumber:    build.BuildNumber,
	})
	if err != nil {
		s.Logger.Error(ctx, "marshal additional fields of a foundation build's audit entry", slog.F("foundation_build_id", build.ID), slog.Error(err))
		fields = []byte("{}")
	}
	audit.BackgroundAudit(ctx, &audit.BackgroundAuditParams[database.FoundationBuild]{
		Audit:            *s.Auditor.Load(),
		Log:              s.Logger,
		UserID:           job.InitiatorID,
		RequestID:        job.ID,
		Time:             time.Time{},
		Status:           status,
		Action:           foundationRunAuditAction(build.Action),
		OrganizationID:   build.OrganizationID,
		IP:               audit.BaggageFromContext(ctx).IP,
		UserAgent:        "",
		AdditionalFields: fields,
		New:              build,
		Old:              database.FoundationBuild{},
	})
	if job.JobStatus != database.ProvisionerJobStatusSucceeded {
		foundations.NotifyBuildFailed(ctx, s.Logger, s.Database, s.NotificationsEnqueuer, foundation, build, foundations.JobBuildFailure(job))
	}
}
