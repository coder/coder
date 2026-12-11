package provisionerdserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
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

// failFoundationBuildHandOver fails the job of a foundation build that is
// not handed to a provisioner daemon. message is the job's error and a line
// in the build's log, and the followers of the log are told that it ended.
// It locks the job's row, and leaves a job that is completed as it is.
//
// It runs on a context of its own, so that the job is failed when the
// session's context is canceled.
func (s *server) failFoundationBuildHandOver(jobID uuid.UUID, message string) error {
	//nolint:gocritic // Provisionerd has specific authz rules.
	ctx := dbauthz.AsProvisionerd(context.Background())
	var (
		logsAfter int64
		failed    bool
	)
	err := s.Database.InTx(func(tx database.Store) error {
		// The read answers sql.ErrNoRows for a job whose build is not
		// found. Such a job is failed all the same.
		job, err := tx.GetProvisionerJobByIDWithLock(ctx, jobID)
		if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
			return xerrors.Errorf("lock job %s: %w", jobID, err)
		}
		if err == nil && job.CompletedAt.Valid {
			return nil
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
		return nil
	}, nil)
	if err != nil {
		return err
	}
	if failed {
		s.publishFoundationHandOverEnd(ctx, jobID, logsAfter)
	}
	return nil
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
