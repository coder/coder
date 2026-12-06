package migrations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/buildinfo"
)

// attempt is the record of one upgrade attempt, saved in
// database_migration_attempts and database_migration_versions.
type attempt struct {
	id             uuid.UUID
	coderVersion   string
	initialVersion int
	targetVersion  int
	finalVersion   sql.NullInt64
	startedAt      time.Time
	finishedAt     sql.NullTime
	lockWait       time.Duration
	failedVersion  sql.NullInt64
	failedSQLState sql.NullString
	xid            string
	xactStatus     sql.NullString
	// steps are the migrations the attempt committed. Their number is saved
	// as applied.
	steps []stepTime
}

type stepTime struct {
	migrationRef
	duration time.Duration
}

// startRecord saves the start of this attempt when migrations are pending.
// It runs under the migration lock, so the write runs on its own goroutine
// and the migration does not wait for it.
func (r *reporter) startRecord() {
	if !r.record || r.total == 0 {
		return
	}
	r.attemptID = uuid.New()
	start := r.attemptRow()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), observerQueryTimeout)
		defer cancel()
		//nolint:errcheck,revive // The end write saves the whole row and logs its own error.
		saveAttempt(ctx, r.observerDB, start)
	}()
}

// finishRecord runs after the migration transaction ended. It saves the end of
// this attempt and resolves attempts left by stopped instances.
func (r *reporter) finishRecord(res runResult) {
	if !r.record {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), observerQueryTimeout)
	defer cancel()

	var err error
	if r.attemptID != uuid.Nil {
		err = saveAttempt(ctx, r.observerDB, r.attemptEnd(res))
	}

	err = errors.Join(err, resolveInterrupted(ctx, r.observerDB))

	// The tables do not exist until the migration that adds them commits.
	var pgErr *pq.Error
	if err != nil && (!errors.As(err, &pgErr) || pgErr.Code.Name() != "undefined_table") {
		r.logger.Warn(context.Background(), msgRecordFailed, slog.Error(err))
	}
}

// attemptRow is this run's record as known when the migrations start.
func (r *reporter) attemptRow() attempt {
	return attempt{
		id:           r.attemptID,
		coderVersion: buildinfo.Version(),
		// An empty database has no version; it is saved as 0.
		initialVersion: max(r.fromVersion, 0),
		targetVersion:  r.targetVersion,
		startedAt:      r.runStart,
		lockWait:       r.lockWait,
		xid:            r.xid,
	}
}

// attemptEnd is this run's record with the end of the attempt.
func (r *reporter) attemptEnd(res runResult) attempt {
	end := r.attemptRow()
	end.finishedAt = sql.NullTime{Time: res.now, Valid: true}
	if res.finalVersion != database.NilVersion {
		end.finalVersion = sql.NullInt64{Int64: int64(res.finalVersion), Valid: true}
	}
	// An unknown status stays NULL, so the next start resolves it.
	if res.xactStatus != xactUnknown {
		end.xactStatus = sql.NullString{String: res.xactStatus, Valid: true}
	}
	if res.xactStatus == xactCommitted {
		end.steps = r.steps
	}
	if r.failed != nil {
		end.failedVersion = sql.NullInt64{Int64: int64(r.failed.version), Valid: true}
		if pgErr := r.failed.pgError(); pgErr != nil {
			end.failedSQLState = sql.NullString{String: string(pgErr.Code), Valid: true}
		}
	}
	return end
}

// resolveInterrupted sets transaction_status of attempts whose instance
// stopped before it saved the end. It skips transactions that are still in
// progress.
func resolveInterrupted(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `
		UPDATE database_migration_attempts
		SET transaction_status = pg_xact_status(transaction_id)
		WHERE transaction_status IS NULL
			-- IDs from a database restored onto another server can be in the
			-- future, which pg_xact_status rejects.
			AND CASE WHEN transaction_id < pg_current_xact_id()
				THEN pg_xact_status(transaction_id) IN ('committed', 'aborted')
			END
	`)
	if err != nil {
		return xerrors.Errorf("resolve interrupted attempts: %w", err)
	}
	return nil
}

// saveAttempt inserts the attempt, or updates it with the end of the
// attempt, and inserts the durations of its migrations. It is one statement,
// so both tables are saved or neither is.
func saveAttempt(ctx context.Context, db *sql.DB, a attempt) error {
	versions := make([]int64, 0, len(a.steps))
	names := make([]string, 0, len(a.steps))
	durations := make([]int64, 0, len(a.steps))
	for _, s := range a.steps {
		versions = append(versions, int64(s.version))
		names = append(names, s.name)
		durations = append(durations, s.duration.Milliseconds())
	}
	_, err := db.ExecContext(ctx, `
		WITH attempt AS (
			INSERT INTO database_migration_attempts (
				id, coder_version, initial_schema_version, target_schema_version,
				final_schema_version, started_at, finished_at, lock_wait_ms, applied,
				failed_version, failed_sqlstate, transaction_id, transaction_status
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::xid8, $13)
			ON CONFLICT (id) DO UPDATE SET
				final_schema_version = EXCLUDED.final_schema_version,
				finished_at = EXCLUDED.finished_at,
				applied = EXCLUDED.applied,
				failed_version = EXCLUDED.failed_version,
				failed_sqlstate = EXCLUDED.failed_sqlstate,
				transaction_status = EXCLUDED.transaction_status
			-- A start that arrives late must not overwrite the end.
			WHERE EXCLUDED.finished_at IS NOT NULL
		)
		INSERT INTO database_migration_versions (attempt_id, version, name, duration_ms)
		SELECT $1, * FROM unnest($14::bigint[], $15::text[], $16::bigint[])
	`, a.id, a.coderVersion, a.initialVersion, a.targetVersion,
		a.finalVersion, a.startedAt, a.finishedAt, a.lockWait.Milliseconds(), len(a.steps),
		a.failedVersion, a.failedSQLState, a.xid, a.xactStatus,
		pq.Array(versions), pq.Array(names), pq.Array(durations))
	if err != nil {
		return xerrors.Errorf("save attempt: %w", err)
	}
	return nil
}
