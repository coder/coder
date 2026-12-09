package migrations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	migratedb "github.com/golang-migrate/migrate/v4/database"
	"github.com/google/uuid"
	"github.com/lib/pq"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/buildinfo"
	"github.com/coder/coder/v2/coderd/database"
)

type stepTime struct {
	migrationRef
	duration time.Duration
}

// recordAttemptStart saves the start of this attempt. It runs under the
// migration lock, so the write runs on its own goroutine and the migration
// does not wait for it.
func (r *reporter) recordAttemptStart() {
	if !r.recordAttempts {
		return
	}
	r.attemptID = uuid.New()
	start := r.attemptRow()
	r.attemptStart.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), observerQueryTimeout)
		defer cancel()
		//nolint:errcheck,revive // The end write saves the whole row and logs its own error.
		database.New(r.observerDB).UpsertDatabaseMigrationAttempt(ctx, start)
	})
}

// recordAttemptEnd saves the end of this attempt after the migration
// transaction ended. It waits for the start write first, so the start can't
// overwrite the end.
func (r *reporter) recordAttemptEnd(res runResult) {
	if r.attemptID == uuid.Nil {
		return
	}
	r.attemptStart.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), observerQueryTimeout)
	defer cancel()
	err := database.New(r.observerDB).UpsertDatabaseMigrationAttempt(ctx, r.attemptEnd(res))

	// The tables are missing when the upgrade that adds them fails.
	var pgErr *pq.Error
	if err != nil && (!errors.As(err, &pgErr) || pgErr.Code.Name() != "undefined_table") {
		r.logger.Warn(context.Background(), msgRecordFailed, slog.Error(err))
	}
}

// attemptRow is this run's record as known when the migrations start.
func (r *reporter) attemptRow() database.UpsertDatabaseMigrationAttemptParams {
	return database.UpsertDatabaseMigrationAttemptParams{
		ID:           r.attemptID,
		CoderVersion: buildinfo.Version(),
		// An empty database has no version; it is saved as 0.
		InitialSchemaVersion: int64(max(r.fromVersion, 0)),
		TargetSchemaVersion:  int64(r.targetVersion),
		FinalSchemaVersion:   sql.NullInt64{},
		StartedAt:            r.runStart,
		FinishedAt:           sql.NullTime{},
		LockWaitMs:           r.lockWait.Milliseconds(),
		FailedVersion:        sql.NullInt64{},
		FailedSqlstate:       sql.NullString{},
		TransactionID:        r.xid,
		TransactionStatus:    sql.NullString{},
		// attemptEnd adds the migrations of a committed attempt.
		Versions:    []int64{},
		Names:       []string{},
		DurationsMs: []int64{},
	}
}

// attemptEnd is this run's record with the end of the attempt.
func (r *reporter) attemptEnd(res runResult) database.UpsertDatabaseMigrationAttemptParams {
	end := r.attemptRow()
	end.FinishedAt = sql.NullTime{Time: res.now, Valid: true}
	if res.finalVersion != migratedb.NilVersion {
		end.FinalSchemaVersion = sql.NullInt64{Int64: int64(res.finalVersion), Valid: true}
	}
	// An unknown status stays NULL, so dbpurge resolves it later.
	if res.xactStatus != xactUnknown {
		end.TransactionStatus = sql.NullString{String: res.xactStatus, Valid: true}
	}
	// Only the migrations of a committed attempt are saved.
	if res.xactStatus == xactCommitted {
		for _, s := range r.steps {
			end.Versions = append(end.Versions, int64(s.version))
			end.Names = append(end.Names, s.name)
			end.DurationsMs = append(end.DurationsMs, s.duration.Milliseconds())
		}
	}
	if r.failed != nil {
		end.FailedVersion = sql.NullInt64{Int64: int64(r.failed.version), Valid: true}
		if pgErr := r.failed.pgError(); pgErr != nil {
			end.FailedSqlstate = sql.NullString{String: string(pgErr.Code), Valid: true}
		}
	}
	return end
}
