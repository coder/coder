package provisionerdserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/provisionersdk"
)

// foundationHandOverLogStage is the stage of the lines that coderd writes
// into the log of a foundation build that it ends at the hand-over to a
// provisioner daemon.
const foundationHandOverLogStage = "Handing the build to a provisioner"

// foundationHandOverFailed is the error of the job of a foundation build
// whose hand-over failed for a cause that foundations.PickUpRefusal does not
// name. The cause is in the server's log, with the job's ID.
const foundationHandOverFailed = "The build could not be handed to a provisioner. The Coder server's log holds the cause."

// isFoundationGone reports whether err is the error of foundations.WithLock
// for a foundation that does not exist or is deleted.
func isFoundationGone(err error) bool {
	return xerrors.Is(err, sql.ErrNoRows)
}

// errFoundationBuildEnded is the error of the hand-over of a foundation
// build whose job is completed. The job is left as it is.
var errFoundationBuildEnded = xerrors.New("the foundation build has ended")

// handOverFailure says how far the hand-over of a job got before it failed.
type handOverFailure int

const (
	// handOverNotSent is a hand-over that failed before the job was sent. No
	// provisioner daemon has the job.
	handOverNotSent handOverFailure = iota
	// handOverSendFailed is a hand-over whose send failed. The daemon may
	// hold the job all the same.
	handOverSendFailed
)

// failFoundationBuildHandOver fails the job of a foundation build that is
// not handed to a provisioner daemon. message is the job's error and a line
// in the build's log, and the followers of the log are told that it ended.
// It locks the job's row, and leaves a job that is completed as it is.
//
// After handOverNotSent, a job that is completed awaits no result of a
// daemon, as foundations.ExpectNoLateResult has it. After
// handOverSendFailed it goes on awaiting one.
//
// The job that it fails is notified of.
//
// It runs on a context of its own, so that the job is failed when the
// session's context is canceled.
func (s *server) failFoundationBuildHandOver(jobID uuid.UUID, message string, failure handOverFailure) error {
	//nolint:gocritic // Provisionerd has specific authz rules.
	ctx := dbauthz.AsProvisionerd(context.Background())
	var (
		logsAfter int64
		failed    bool
		// ended is how the job ended, when it was failed.
		ended foundations.BuildFailure
	)
	err := s.Database.InTx(func(tx database.Store) error {
		// The read answers sql.ErrNoRows for a job whose build is not
		// found. Such a job is failed all the same.
		job, err := tx.GetProvisionerJobByIDWithLock(ctx, jobID)
		if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
			return xerrors.Errorf("lock job %s: %w", jobID, err)
		}
		if err == nil && job.CompletedAt.Valid {
			if failure == handOverSendFailed {
				return nil
			}
			return foundations.ExpectNoLateResult(ctx, tx, job)
		}
		now := s.timeNow()
		logsAfter, err = insertFoundationHandOverLog(ctx, tx, jobID, now, message)
		if err != nil {
			return err
		}
		err = tx.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
			ID:          jobID,
			UpdatedAt:   now,
			CompletedAt: sql.NullTime{Time: now, Valid: true},
			Error:       sql.NullString{String: message, Valid: true},
			ErrorCode:   sql.NullString{},
		})
		if err != nil {
			return xerrors.Errorf("complete job %s: %w", jobID, err)
		}
		failed = true
		ended = foundations.JobBuildFailure(job)
		return nil
	}, nil)
	if err != nil {
		return err
	}
	if failed {
		s.publishFoundationHandOverEnd(ctx, jobID, logsAfter)
		s.notifyFoundationHandOverFailed(ctx, jobID, ended)
	}
	return nil
}

// notifyFoundationHandOverFailed notifies of the failure of the job of a
// foundation build that failFoundationBuildHandOver failed, as
// foundations.NotifyBuildFailed does. failure is how the job ended. A read
// that fails is logged at warn.
func (s *server) notifyFoundationHandOverFailed(ctx context.Context, jobID uuid.UUID, failure foundations.BuildFailure) {
	logger := s.Logger.With(slog.F("job_id", jobID))
	build, err := s.Database.GetFoundationBuildByJobID(ctx, jobID)
	if err != nil {
		logger.Warn(ctx, "get foundation build of a job whose hand-over failed", slog.Error(err))
		return
	}
	foundation, err := s.Database.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		logger.Warn(ctx, "get foundation of a job whose hand-over failed", slog.Error(err))
		return
	}
	foundations.NotifyBuildFailed(ctx, s.Logger, s.Database, s.NotificationsEnqueuer, foundation, build, failure)
}

// foundationRunNotSent is the line in the log of an Apply or a Destroy whose
// hand-over to its provisioner daemon could not be sent.
const foundationRunNotSent = "The connection to the provisioner daemon broke while the build was handed to it. The build was ended."

// endFoundationRunNotSent ends the job of an Apply or a Destroy whose
// hand-over could not be sent as a forced cancel ends it. The daemon may
// hold the build all the same: it is told to stop, and what it returns is
// stored as foundations.StoreLateResult stores it. The cause is a line in
// the build's log, and the followers of the log are told that it ended.
//
// It returns false, and ends nothing, for a job that is no Apply or Destroy
// of a foundation, for a job that is completed, and when it could not end
// the job. A job that it ends is notified of.
func (s *server) endFoundationRunNotSent(logger slog.Logger, job database.ProvisionerJob) bool {
	if job.Type != database.ProvisionerJobTypeFoundationBuild {
		return false
	}
	//nolint:gocritic // Provisionerd has specific authz rules.
	ctx := dbauthz.AsProvisionerd(context.Background())
	build, err := s.Database.GetFoundationBuildByJobID(ctx, job.ID)
	if err != nil {
		logger.Error(s.lifecycleCtx, "get foundation build of a job that was not sent", slog.Error(err))
		return false
	}
	if build.Action != database.FoundationBuildActionApply && build.Action != database.FoundationBuildActionDestroy {
		return false
	}
	foundation, err := s.Database.GetFoundationByID(ctx, build.FoundationID)
	if err != nil {
		logger.Error(s.lifecycleCtx, "get foundation of a job that was not sent", slog.Error(err))
		return false
	}

	var logsAfter int64
	err = foundations.WithLock(ctx, s.Database, s.Authorizer, foundation, policy.ActionApply, func(tx database.Store, locked *foundations.Locked) error {
		now := s.timeNow()
		_, err := locked.ForceCancel(ctx, build, now)
		if err != nil {
			return err
		}
		logsAfter, err = insertFoundationHandOverLog(ctx, tx, job.ID, now, foundationRunNotSent)
		return err
	})
	if errors.Is(err, foundations.ErrBuildEnded) {
		return false
	}
	if err != nil {
		logger.Error(s.lifecycleCtx, "end foundation build that was not sent", slog.Error(err))
		return false
	}
	s.publishFoundationHandOverEnd(ctx, job.ID, logsAfter)
	foundations.NotifyBuildFailed(ctx, s.Logger, s.Database, s.NotificationsEnqueuer, foundation, build, foundations.BuildCanceled)
	return true
}

// insertFoundationHandOverLog writes the line into the job's log, and
// returns the ID of the log before it.
func insertFoundationHandOverLog(ctx context.Context, tx database.Store, jobID uuid.UUID, now time.Time, line string) (int64, error) {
	inserted, err := tx.InsertProvisionerJobLogs(ctx, database.InsertProvisionerJobLogsParams{
		JobID:     jobID,
		CreatedAt: []time.Time{now},
		Source:    []database.LogSource{database.LogSourceProvisionerDaemon},
		Level:     []database.LogLevel{database.LogLevelError},
		Stage:     []string{foundationHandOverLogStage},
		Output:    []string{line},
	})
	if err != nil {
		return 0, xerrors.Errorf("write log of job %s: %w", jobID, err)
	}
	return inserted[0].ID - 1, nil
}

// publishFoundationHandOverEnd tells the followers of the job's log that a
// line was written after the log with the given ID, and that the log ended.
func (s *server) publishFoundationHandOverEnd(ctx context.Context, jobID uuid.UUID, after int64) {
	for _, message := range []provisionersdk.ProvisionerJobLogsNotifyMessage{
		{CreatedAfter: after, EndOfLogs: false},
		{CreatedAfter: 0, EndOfLogs: true},
	} {
		data, err := json.Marshal(message)
		if err != nil {
			s.Logger.Error(ctx, "marshal job log notification", slog.F("job_id", jobID), slog.Error(err))
			return
		}
		if err := s.Pubsub.Publish(provisionersdk.ProvisionerJobLogsNotifyChannel(jobID), data); err != nil {
			s.Logger.Warn(ctx, "publish job log notification", slog.F("job_id", jobID), slog.Error(err))
		}
	}
}
