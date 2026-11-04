package provisionerdserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// acquireFoundationBuild builds the payload of an acquired foundation build
// and records the state build it starts from. An error fails the job before
// the daemon receives it; its message becomes the job's error, so it must not
// contain state or other secrets.
func (s *server) acquireFoundationBuild(ctx context.Context, job database.ProvisionerJob, build database.FoundationBuild) (*proto.AcquiredJob_FoundationBuild, error) {
	var input FoundationBuildJob
	if err := json.Unmarshal(job.Input, &input); err != nil {
		return nil, xerrors.Errorf("unmarshal job input %q: %w", job.Input, err)
	}
	if input.FoundationBuildID != build.ID {
		return nil, xerrors.Errorf("job input names foundation build %s, but the job belongs to foundation build %s", input.FoundationBuildID, build.ID)
	}
	action, err := convertFoundationBuildAction(build.Action)
	if err != nil {
		return nil, err
	}

	current, err := s.Database.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		return nil, xerrors.Errorf("get foundation: %w", err)
	}
	if current.Deleted {
		return nil, xerrors.New("The foundation was deleted.")
	}
	if build.Action != database.FoundationBuildActionPlan && !foundation.HoldsFence(current, build.ID) {
		return nil, xerrors.New("The build does not hold the foundation's build fence, so it cannot change the foundation.")
	}
	version, err := s.Database.GetFoundationVersionByID(ctx, build.FoundationVersionID)
	if err != nil {
		return nil, xerrors.Errorf("get foundation version: %w", err)
	}
	// The archive reaches the daemon as the job's file.
	if job.StorageMethod != database.ProvisionerStorageMethodFile || job.FileID != version.FileID {
		return nil, xerrors.Errorf("job file %s is not the archive of foundation version %s", job.FileID, version.ID)
	}

	// Destroy protection was checked when the build was created, but
	// workspaces may have started depending on the foundation since.
	if build.Action == database.FoundationBuildActionDestroy && current.PreventDestroyWithWorkspaces {
		dependents, err := s.Database.CountFoundationDependentWorkspaces(ctx, current.ID)
		if err != nil {
			return nil, xerrors.Errorf("count dependent workspaces: %w", err)
		}
		if dependents > 0 {
			return nil, xerrors.Errorf("Destroy protection is on and %d workspaces depend on the foundation, so the Destroy was not started. Delete the dependent workspaces, or detach their templates and restart the workspaces, or turn off destroy protection, then try again.", dependents)
		}
	}

	var expectedPlan *sdkproto.FoundationPlanSummary
	if input.PlanBuildID.Valid {
		expectedPlan, err = s.reviewedFoundationPlan(ctx, current, input.PlanBuildID.UUID)
		if err != nil {
			return nil, err
		}
	}

	var state []byte
	if current.StateBuildID.Valid {
		row, err := s.Database.GetFoundationBuildProvisionerStateByID(ctx, current.StateBuildID.UUID)
		if err != nil {
			return nil, xerrors.Errorf("get foundation state: %w", err)
		}
		state = row.ProvisionerState
	}
	err = s.Database.UpdateFoundationBuildInputStateByID(ctx, database.UpdateFoundationBuildInputStateByIDParams{
		ID:                build.ID,
		InputStateBuildID: current.StateBuildID,
		UpdatedAt:         s.timeNow(),
	})
	if err != nil {
		return nil, xerrors.Errorf("record input state build: %w", err)
	}

	// The Terraform provisioner destroys everything in the state when the
	// transition is DESTROY.
	transition := sdkproto.WorkspaceTransition_START
	if build.Action == database.FoundationBuildActionDestroy {
		transition = sdkproto.WorkspaceTransition_DESTROY
	}
	templateIDs := make([]string, 0, len(build.TemplateIDs))
	for _, id := range build.TemplateIDs {
		templateIDs = append(templateIDs, id.String())
	}

	return &proto.AcquiredJob_FoundationBuild{
		Action: action,
		State:  state,
		// A foundation does not consume its own outputs, so the snapshot
		// fields stay empty.
		Metadata: &sdkproto.Metadata{
			CoderUrl:              s.AccessURL.String(),
			WorkspaceTransition:   transition,
			FoundationId:          current.ID.String(),
			FoundationName:        current.Name,
			FoundationTemplateIds: templateIDs,
		},
		ExpectedPlan:    expectedPlan,
		DenyDestructive: input.DenyDestructive,
	}, nil
}

// reviewedFoundationPlan returns the plan summary of the Plan an Apply was
// reviewed with, for the provisioner to compare with the Apply's own plan.
func (s *server) reviewedFoundationPlan(ctx context.Context, current database.Foundation, planBuildID uuid.UUID) (*sdkproto.FoundationPlanSummary, error) {
	plan, err := s.Database.GetFoundationBuildByID(ctx, planBuildID)
	if err != nil {
		return nil, xerrors.Errorf("get reviewed plan: %w", err)
	}
	if plan.FoundationID != current.ID || plan.Action != database.FoundationBuildActionPlan {
		return nil, xerrors.Errorf("reviewed build %s is not a Plan of the foundation", plan.ID)
	}
	if !plan.PlanSummary.Valid {
		return nil, xerrors.Errorf("The reviewed Plan %s has no plan summary to compare the Apply with.", plan.ID)
	}
	var summary codersdk.FoundationPlanSummary
	if err := json.Unmarshal(plan.PlanSummary.RawMessage, &summary); err != nil {
		return nil, xerrors.Errorf("decode reviewed plan summary: %w", err)
	}
	return foundation.PlanSummaryToProto(summary), nil
}

// completeFoundationBuildJob records the result of a foundation build that
// Terraform finished. An Apply or Destroy that holds the build fence moves the
// foundation to the state it returned: an Apply publishes its outputs and a
// Destroy clears them. A result that arrives after the job was completed, for
// example by the job reaper, leaves the foundation unchanged.
func (s *server) completeFoundationBuildJob(ctx context.Context, jobID uuid.UUID, jobType *proto.CompletedJob_FoundationBuild_) error {
	result := jobType.FoundationBuild
	var (
		// rejectErr is returned once the transaction commits, when the
		// result could not be recorded on the foundation.
		rejectErr error
		// failedHere is true when this call completed the job as failed.
		failedHere bool
		// finished is set when this call completed the job.
		finished *finishedFoundationBuild
	)
	err := s.Database.InTx(func(tx database.Store) error {
		rejectErr, failedHere, finished = nil, false, nil
		job, build, err := lockFoundationBuildJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		now := s.timeNow()
		if job.CompletedAt.Valid {
			rejectErr = xerrors.New("job already completed; the foundation was not changed")
			return storeLateFoundationState(ctx, tx, build, result.GetState(), now)
		}

		planSummary := build.PlanSummary
		if result.GetPlanSummary() != nil {
			raw, err := json.Marshal(foundation.PlanSummaryFromProto(result.GetPlanSummary()))
			if err != nil {
				return xerrors.Errorf("encode plan summary: %w", err)
			}
			planSummary = pqtype.NullRawMessage{RawMessage: raw, Valid: true}
		}

		var jobError string
		switch build.Action {
		case database.FoundationBuildActionPlan:
			err = tx.UpdateFoundationBuildResultByID(ctx, database.UpdateFoundationBuildResultByIDParams{
				ID:               build.ID,
				PlanSummary:      planSummary,
				StateDisposition: build.StateDisposition,
				UpdatedAt:        now,
			})
			if err != nil {
				return xerrors.Errorf("update foundation build result: %w", err)
			}
		case database.FoundationBuildActionApply, database.FoundationBuildActionDestroy:
			current, err := tx.GetFoundationByID(ctx, build.FoundationID)
			if err != nil {
				return xerrors.Errorf("get foundation: %w", err)
			}
			if !foundation.HoldsFence(current, build.ID) {
				jobError = "The build no longer holds the foundation's build fence, so its result was not recorded and the foundation was not changed."
				rejectErr = xerrors.New(jobError)
				failedHere = true
				err = storeLateFoundationState(ctx, tx, build, result.GetState(), now)
				if err != nil {
					return err
				}
				break
			}
			jobError, err = recordFoundationMutation(ctx, tx, build, current, result, planSummary, now)
			if err != nil {
				return err
			}
		default:
			return xerrors.Errorf("unknown foundation build action %q", build.Action)
		}

		err = tx.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          jobID,
			UpdatedAt:   now,
			CompletedAt: sql.NullTime{Time: now, Valid: true},
			Error:       sql.NullString{String: jobError, Valid: jobError != ""},
			ErrorCode:   sql.NullString{},
		})
		if err != nil {
			return xerrors.Errorf("update provisioner job: %w", err)
		}
		err = s.insertProvisionerJobTimings(ctx, tx, jobID, result.GetTimings(), slog.F("foundation_build_id", build.ID))
		if err != nil {
			return err
		}
		finished, err = foundationBuildOutcome(ctx, tx, job, build.ID, jobError != "")
		return err
	}, nil)
	if err != nil {
		return err
	}
	s.recordFoundationBuild(finished)
	if rejectErr != nil {
		if failedHere {
			if err := s.publishEndOfLogs(ctx, jobID); err != nil {
				return err
			}
		}
		s.jobFinished(jobID)
		return rejectErr
	}
	return nil
}

// recordFoundationMutation records a finished Apply or Destroy that holds the
// build fence and releases the fence. It returns the error to fail the job
// with when Terraform succeeded but the foundation cannot take its result.
func recordFoundationMutation(
	ctx context.Context,
	tx database.Store,
	build database.FoundationBuild,
	current database.Foundation,
	result *proto.CompletedJob_FoundationBuild,
	planSummary pqtype.NullRawMessage,
	now time.Time,
) (string, error) {
	state := result.GetState()
	if len(state) == 0 {
		// Terraform always writes state, so there is nothing trustworthy
		// to move the foundation to.
		err := foundation.InterruptBuild(ctx, tx, build, nil, now)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("The %s finished without returning Terraform state. Its outcome is unknown; reconcile required.", foundationBuildActionName(build.Action)), nil
	}

	// Terraform finished, so the returned state is authoritative.
	err := tx.UpdateFoundationBuildProvisionerStateByID(ctx, database.UpdateFoundationBuildProvisionerStateByIDParams{
		ID:               build.ID,
		ProvisionerState: state,
		UpdatedAt:        now,
	})
	if err != nil {
		return "", xerrors.Errorf("update foundation build state: %w", err)
	}
	err = tx.UpdateFoundationBuildResultByID(ctx, database.UpdateFoundationBuildResultByIDParams{
		ID:          build.ID,
		PlanSummary: planSummary,
		StateDisposition: database.NullFoundationStateDisposition{
			FoundationStateDisposition: database.FoundationStateDispositionCheckpoint,
			Valid:                      true,
		},
		UpdatedAt: now,
	})
	if err != nil {
		return "", xerrors.Errorf("update foundation build result: %w", err)
	}

	var (
		status           database.FoundationStatus
		outputSnapshotID uuid.NullUUID
		jobError         string
	)
	switch build.Action {
	case database.FoundationBuildActionApply:
		snapshot, err := foundation.EncodeSnapshot(result.GetOutputs())
		if foundation.IsOutputsError(err) {
			// The infrastructure changed, so the state moves, but the
			// outputs stay the previous ones so workspaces keep starting.
			status = database.FoundationStatusFailed
			outputSnapshotID = current.OutputSnapshotID
			jobError = fmt.Sprintf("Terraform applied the changes, but the outputs were not published: %s. The foundation keeps its previous outputs.", err)
			break
		}
		if err != nil {
			return "", xerrors.Errorf("encode outputs: %w", err)
		}
		templateIDs := build.TemplateIDs
		if templateIDs == nil {
			templateIDs = []uuid.UUID{}
		}
		inserted, err := tx.InsertFoundationOutputSnapshot(ctx, database.InsertFoundationOutputSnapshotParams{
			ID:              uuid.New(),
			FoundationID:    current.ID,
			BuildID:         build.ID,
			PublicValues:    snapshot.PublicValues,
			SensitiveValues: snapshot.SensitiveValues,
			// dbcrypt sets the key when it encrypts the sensitive values.
			SensitiveValuesKeyID: sql.NullString{},
			OutputMetadata:       snapshot.OutputMetadata,
			TemplateIDs:          templateIDs,
			CreatedAt:            now,
		})
		if err != nil {
			return "", xerrors.Errorf("insert output snapshot: %w", err)
		}
		status = database.FoundationStatusApplied
		outputSnapshotID = uuid.NullUUID{UUID: inserted.ID, Valid: true}
	case database.FoundationBuildActionDestroy:
		status = database.FoundationStatusDestroyed
		outputSnapshotID = uuid.NullUUID{}
	default:
		return "", xerrors.Errorf("foundation build action %q does not change the foundation", build.Action)
	}

	_, err = tx.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		Status:           status,
		StateBuildID:     uuid.NullUUID{UUID: build.ID, Valid: true},
		OutputSnapshotID: outputSnapshotID,
		FoundationID:     current.ID,
		BuildID:          build.ID,
	})
	if err != nil {
		return "", xerrors.Errorf("complete foundation build: %w", err)
	}

	if build.Action == database.FoundationBuildActionDestroy && build.DeleteOnSuccess {
		err = tx.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			ID:        current.ID,
			UpdatedAt: now,
		})
		if err != nil {
			return "", xerrors.Errorf("delete foundation: %w", err)
		}
		err = tx.ClearTemplatesFoundationByFoundationID(ctx, database.ClearTemplatesFoundationByFoundationIDParams{
			FoundationID: current.ID,
			UpdatedAt:    now,
		})
		if err != nil {
			return "", xerrors.Errorf("detach templates: %w", err)
		}
	}
	return jobError, nil
}

// failFoundationBuildJob records a foundation build that failed. How much of
// the returned state to trust depends on its disposition. A result that
// arrives after the job was completed, for example by the job reaper, leaves
// the foundation unchanged.
func (s *server) failFoundationBuildJob(ctx context.Context, failJob *proto.FailedJob, jobID uuid.UUID) error {
	if failJob.Type != nil && failJob.GetFoundationBuild() == nil {
		return xerrors.Errorf("failed job payload %T does not match the foundation build job", failJob.Type)
	}
	// A missing payload carries no state and reports the zero disposition,
	// UNKNOWN, since nothing says whether Terraform ran.
	result := failJob.GetFoundationBuild()

	var (
		failedJob database.ProvisionerJob
		lateErr   error
		finished  *finishedFoundationBuild
	)
	err := s.Database.InTx(func(tx database.Store) error {
		lateErr, finished = nil, nil
		job, build, err := lockFoundationBuildJob(ctx, tx, jobID)
		if err != nil {
			return err
		}
		now := s.timeNow()
		if job.CompletedAt.Valid {
			lateErr = xerrors.New("job already completed")
			return storeLateFoundationState(ctx, tx, build, result.GetState(), now)
		}

		job.CompletedAt = sql.NullTime{Time: now, Valid: true}
		job.Error = sql.NullString{String: failJob.Error, Valid: failJob.Error != ""}
		job.ErrorCode = sql.NullString{String: failJob.ErrorCode, Valid: failJob.ErrorCode != ""}
		failedJob = job
		err = tx.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          jobID,
			CompletedAt: job.CompletedAt,
			UpdatedAt:   now,
			Error:       job.Error,
			ErrorCode:   job.ErrorCode,
		})
		if err != nil {
			return xerrors.Errorf("update provisioner job: %w", err)
		}
		err = s.insertProvisionerJobTimings(ctx, tx, jobID, result.GetTimings(), slog.F("foundation_build_id", build.ID))
		if err != nil {
			return err
		}
		err = s.recordFailedFoundationBuild(ctx, tx, jobID, build, result, now)
		if err != nil {
			return err
		}
		finished, err = foundationBuildOutcome(ctx, tx, job, build.ID, true)
		return err
	}, nil)
	if err != nil {
		return err
	}
	if lateErr != nil {
		s.jobFinished(jobID)
		return lateErr
	}
	s.recordFoundationBuild(finished)
	s.reportFailedJob(failedJob)
	if err := s.publishEndOfLogs(ctx, jobID); err != nil {
		return err
	}
	s.jobFinished(jobID)
	return nil
}

// recordFailedFoundationBuild records on the foundation a build whose job
// failed. How much of the returned state to trust depends on its
// disposition.
func (s *server) recordFailedFoundationBuild(ctx context.Context, tx database.Store, jobID uuid.UUID, build database.FoundationBuild, result *proto.FailedJob_FoundationBuild, now time.Time) error {
	if build.Action == database.FoundationBuildActionPlan {
		// A Plan changes nothing.
		return nil
	}

	current, err := tx.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		return xerrors.Errorf("get foundation: %w", err)
	}
	if !foundation.HoldsFence(current, build.ID) {
		s.Logger.Warn(ctx, "failed foundation build no longer holds the build fence, leaving the foundation unchanged",
			slog.F("job_id", jobID), slog.F("foundation_build_id", build.ID))
		return storeLateFoundationState(ctx, tx, build, result.GetState(), now)
	}

	disposition := result.GetStateDisposition()
	if disposition == proto.StateDisposition_CHECKPOINT && len(result.GetState()) == 0 {
		// Terraform always writes state, so an empty checkpoint cannot be
		// trusted.
		disposition = proto.StateDisposition_UNKNOWN
	}
	switch disposition {
	case proto.StateDisposition_CHECKPOINT:
		return checkpointFailedFoundationBuild(ctx, tx, build, current, result.GetState(), now)
	case proto.StateDisposition_UNCHANGED:
		return foundation.ReleaseUnstartedBuild(ctx, tx, build, now)
	default:
		return foundation.InterruptBuild(ctx, tx, build, result.GetState(), now)
	}
}

// finishedFoundationBuild is a foundation build job that a call completed,
// as counted by the coderd_foundation_builds_total metric.
type finishedFoundationBuild struct {
	action database.FoundationBuildAction
	result string
}

// foundationBuildOutcome classifies a foundation build job that the
// transaction completed, from the build's final state disposition.
func foundationBuildOutcome(ctx context.Context, tx database.Store, job database.ProvisionerJob, buildID uuid.UUID, failed bool) (*finishedFoundationBuild, error) {
	build, err := tx.GetFoundationBuildByID(ctx, buildID)
	if err != nil {
		return nil, xerrors.Errorf("get foundation build: %w", err)
	}
	return &finishedFoundationBuild{
		action: build.Action,
		result: foundationBuildResult(job.CanceledAt.Valid, failed, build.StateDisposition),
	}, nil
}

// recordFoundationBuild counts a finished foundation build job, if any.
func (s *server) recordFoundationBuild(finished *finishedFoundationBuild) {
	if s.metrics == nil || finished == nil {
		return
	}
	s.metrics.RecordFoundationBuild(finished.action, finished.result)
}

// checkpointFailedFoundationBuild records an Apply or Destroy that failed
// after Terraform exited normally: its state becomes authoritative, the
// foundation keeps its outputs, and its status is failed.
func checkpointFailedFoundationBuild(ctx context.Context, tx database.Store, build database.FoundationBuild, current database.Foundation, state []byte, now time.Time) error {
	err := tx.UpdateFoundationBuildProvisionerStateByID(ctx, database.UpdateFoundationBuildProvisionerStateByIDParams{
		ID:               build.ID,
		ProvisionerState: state,
		UpdatedAt:        now,
	})
	if err != nil {
		return xerrors.Errorf("update foundation build state: %w", err)
	}
	err = tx.UpdateFoundationBuildResultByID(ctx, database.UpdateFoundationBuildResultByIDParams{
		ID:          build.ID,
		PlanSummary: build.PlanSummary,
		StateDisposition: database.NullFoundationStateDisposition{
			FoundationStateDisposition: database.FoundationStateDispositionCheckpoint,
			Valid:                      true,
		},
		UpdatedAt: now,
	})
	if err != nil {
		return xerrors.Errorf("update foundation build result: %w", err)
	}
	_, err = tx.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		Status:           database.FoundationStatusFailed,
		StateBuildID:     uuid.NullUUID{UUID: build.ID, Valid: true},
		OutputSnapshotID: current.OutputSnapshotID,
		FoundationID:     current.ID,
		BuildID:          build.ID,
	})
	if err != nil {
		return xerrors.Errorf("complete foundation build: %w", err)
	}
	return nil
}

// lockFoundationBuildJob locks a foundation build's job for the rest of the
// transaction, so that the job reaper and cancellation cannot complete it
// while its result is recorded, and returns the job and its build.
func lockFoundationBuildJob(ctx context.Context, tx database.Store, jobID uuid.UUID) (database.ProvisionerJob, database.FoundationBuild, error) {
	job, err := tx.GetProvisionerJobByIDWithLock(ctx, jobID)
	if err != nil {
		return database.ProvisionerJob{}, database.FoundationBuild{}, xerrors.Errorf("get provisioner job: %w", err)
	}
	if job.Type != database.ProvisionerJobTypeFoundationBuild {
		return database.ProvisionerJob{}, database.FoundationBuild{}, xerrors.Errorf("job is a %s, not a foundation build", job.Type)
	}
	build, err := tx.GetFoundationBuildByJobID(ctx, jobID)
	if err != nil {
		return database.ProvisionerJob{}, database.FoundationBuild{}, xerrors.Errorf("get foundation build: %w", err)
	}
	return job, build, nil
}

// storeLateFoundationState keeps state that a build reported after the
// foundation stopped waiting for it, as a candidate that reconcile can offer.
// Only an interrupted build takes it, and never the build that holds the
// foundation's authoritative state, which reconcile may have chosen.
func storeLateFoundationState(ctx context.Context, tx database.Store, build database.FoundationBuild, state []byte, now time.Time) error {
	if len(state) == 0 || !build.StateDisposition.Valid ||
		build.StateDisposition.FoundationStateDisposition != database.FoundationStateDispositionUnknown {
		return nil
	}
	current, err := tx.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		return xerrors.Errorf("get foundation: %w", err)
	}
	if current.StateBuildID.Valid && current.StateBuildID.UUID == build.ID {
		return nil
	}
	err = tx.UpdateFoundationBuildProvisionerStateByID(ctx, database.UpdateFoundationBuildProvisionerStateByIDParams{
		ID:               build.ID,
		ProvisionerState: state,
		UpdatedAt:        now,
	})
	if err != nil {
		return xerrors.Errorf("store candidate state: %w", err)
	}
	return nil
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

func foundationBuildActionName(action database.FoundationBuildAction) string {
	switch action {
	case database.FoundationBuildActionApply:
		return "Apply"
	case database.FoundationBuildActionDestroy:
		return "Destroy"
	default:
		return "Plan"
	}
}
